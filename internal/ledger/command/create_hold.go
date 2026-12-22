package command

import (
	"context"
	"net/http"

	"github.com/kumi-blocks/kura/internal/idempotency"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/money"
	"go.opentelemetry.io/otel"
)

const (
	CreateHoldOperation   = "POST /v1/holds"
	createHoldHashVersion = "kura.create_hold.v1\n"
)

type CreateHoldInput struct {
	IdempotencyKey string
	Request        domain.HoldRequest
}

type HoldOutput struct {
	Hold     domain.Hold
	Replayed bool
}

type CreateHold struct {
	store  domain.PostingStore
	keeper bookkeeper
}

func NewCreateHold(store domain.PostingStore, c clock.Clock) *CreateHold {
	return &CreateHold{store: store, keeper: newBookkeeper(c)}
}

func (uc *CreateHold) Execute(ctx context.Context, in CreateHoldInput) (out HoldOutput, err error) {
	ctx, span := otel.Tracer(instrumentationName).Start(ctx, "command.create_hold")
	defer func() { recordOutcome(span, err) }()

	key, err := idempotency.BuildKey(CreateHoldOperation, createHoldHashVersion, in.IdempotencyKey, in.Request)
	if err != nil {
		return HoldOutput{}, err
	}
	hold, replayed, err := runIdempotent(ctx, uc.store, key, http.StatusCreated,
		func(ctx context.Context, tx domain.PostingTx) (domain.Hold, error, error) {
			hold, reserveErr := uc.reserve(ctx, tx, in.Request)
			return hold, nil, reserveErr
		})
	return HoldOutput{Hold: hold, Replayed: replayed}, err
}

func (uc *CreateHold) reserve(ctx context.Context, tx domain.PostingTx, request domain.HoldRequest) (domain.Hold, error) {
	now := uc.keeper.readNow()
	if err := request.Validate(now); err != nil {
		return domain.Hold{}, err
	}
	if err := tx.CheckLedgerExists(ctx, request.LedgerID); err != nil {
		return domain.Hold{}, err
	}
	if err := tx.CheckAssetsExist(ctx, []money.Asset{request.Asset}); err != nil {
		return domain.Hold{}, err
	}
	accounts, err := loadOpenAccounts(ctx, tx, request.LedgerID, []ids.UUID{request.AccountID})
	if err != nil {
		return domain.Hold{}, err
	}
	hold := domain.Hold{
		ID:          uc.keeper.ids.MustNewV7(),
		LedgerID:    request.LedgerID,
		AccountID:   request.AccountID,
		Asset:       request.Asset,
		BalanceKey:  request.BalanceKey,
		Amount:      request.Amount,
		Status:      domain.HoldStatusPending,
		ExternalID:  request.ExternalID,
		Description: request.Description,
		Metadata:    request.Metadata,
		Version:     1,
		ExpiresAt:   request.ExpiresAt,
	}
	transaction, balance, err := uc.keeper.moveOnHold(ctx, tx, domain.TransactionTypeHold, hold, accounts[request.AccountID], request.Amount)
	if err != nil {
		return domain.Hold{}, err
	}
	hold.CreatedAt = transaction.CreatedAt
	hold.BalanceVersion = balance.Version
	if err := tx.InsertHold(ctx, hold); err != nil {
		return domain.Hold{}, err
	}
	if err := tx.PublishHoldEvent(ctx, hold); err != nil {
		return domain.Hold{}, err
	}
	return hold, nil
}
