package command

import (
	"context"
	"net/http"

	"github.com/kumi-blocks/kura/internal/idempotency"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"go.opentelemetry.io/otel"
)

const (
	CreateTransactionOperation = "POST /v1/transactions"
	requestHashVersion         = "kura.create_transaction.v1\n"
	instrumentationName        = "github.com/kumi-blocks/kura/internal/ledger/command"
)

type CreateTransactionInput struct {
	IdempotencyKey string
	Posting        domain.Posting
}

type CreateTransactionOutput struct {
	Transaction domain.Transaction
	Replayed    bool
}

type CreateTransaction struct {
	store  domain.PostingStore
	keeper bookkeeper
}

func NewCreateTransaction(store domain.PostingStore, c clock.Clock) *CreateTransaction {
	return &CreateTransaction{store: store, keeper: newBookkeeper(c)}
}

func (uc *CreateTransaction) Execute(ctx context.Context, in CreateTransactionInput) (out CreateTransactionOutput, err error) {
	ctx, span := otel.Tracer(instrumentationName).Start(ctx, "command.create_transaction")
	defer func() { recordOutcome(span, err) }()

	key, err := idempotency.BuildKey(CreateTransactionOperation, requestHashVersion, in.IdempotencyKey, in.Posting)
	if err != nil {
		return CreateTransactionOutput{}, err
	}
	transaction, replayed, err := runIdempotent(ctx, uc.store, key, http.StatusCreated,
		func(ctx context.Context, tx domain.PostingTx) (domain.Transaction, error, error) {
			if in.Posting.Noted {
				transaction, recordErr := uc.keeper.record(ctx, tx, in.Posting)
				return transaction, nil, recordErr
			}
			transaction, _, postErr := uc.keeper.post(ctx, tx, postingDraft{posting: in.Posting, kind: domain.TransactionTypePosting})
			return transaction, nil, postErr
		})
	return CreateTransactionOutput{Transaction: transaction, Replayed: replayed}, err
}
