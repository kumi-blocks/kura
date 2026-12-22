package command

import (
	"context"
	"net/http"

	"github.com/kumi-blocks/kura/internal/idempotency"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"go.opentelemetry.io/otel"
)

const (
	CommitHoldOperation   = "POST /v1/holds/{hold_id}/commit"
	CancelHoldOperation   = "POST /v1/holds/{hold_id}/cancel"
	commitHoldHashVersion = "kura.commit_hold.v1\n"
	cancelHoldHashVersion = "kura.cancel_hold.v1\n"
)

type CommitHoldInput struct {
	IdempotencyKey string
	HoldID         ids.UUID
	Posting        domain.Posting
}

type commitRequest struct {
	HoldID  ids.UUID
	Posting domain.Posting
}

type CommitHoldResult struct {
	Hold        domain.Hold
	Transaction domain.Transaction
}

type CommitHoldOutput struct {
	Result   CommitHoldResult
	Replayed bool
}

type CommitHold struct {
	store  domain.PostingStore
	keeper bookkeeper
}

func NewCommitHold(store domain.PostingStore, c clock.Clock) *CommitHold {
	return &CommitHold{store: store, keeper: newBookkeeper(c)}
}

func (uc *CommitHold) Execute(ctx context.Context, in CommitHoldInput) (out CommitHoldOutput, err error) {
	ctx, span := otel.Tracer(instrumentationName).Start(ctx, "command.commit_hold")
	defer func() { recordOutcome(span, err) }()

	key, err := idempotency.BuildKey(CommitHoldOperation, commitHoldHashVersion, in.IdempotencyKey, commitRequest{HoldID: in.HoldID, Posting: in.Posting})
	if err != nil {
		return CommitHoldOutput{}, err
	}
	result, replayed, err := runIdempotent(ctx, uc.store, key, http.StatusOK, func(ctx context.Context, tx domain.PostingTx) (CommitHoldResult, error, error) {
		return uc.commit(ctx, tx, in)
	})
	return CommitHoldOutput{Result: result, Replayed: replayed}, err
}

func (uc *CommitHold) commit(ctx context.Context, tx domain.PostingTx, in CommitHoldInput) (CommitHoldResult, error, error) {
	hold, err := lockPendingHold(ctx, tx, in.HoldID)
	if err != nil {
		return CommitHoldResult{}, nil, err
	}
	if hold.IsExpired(uc.keeper.readNow()) {
		canceled, refusal, expireErr := uc.keeper.expireHold(ctx, tx, hold)
		return CommitHoldResult{Hold: canceled}, refusal, expireErr
	}
	account, err := loadHoldAccount(ctx, tx, hold)
	if err != nil {
		return CommitHoldResult{}, nil, err
	}
	posting, committed, err := uc.keeper.prepareCommit(ctx, tx, hold, account, in.Posting)
	if err != nil {
		return CommitHoldResult{}, nil, err
	}
	transaction, balances, err := uc.keeper.post(ctx, tx, postingDraft{
		posting: posting,
		kind:    domain.TransactionTypeHoldCommit,
		holdID:  hold.ID,
		release: &heldAmount{ref: hold.Ref(), amount: hold.Amount},
	})
	if err != nil {
		return CommitHoldResult{}, nil, err
	}
	settled := hold.Settle(domain.HoldStatusCommitted, transaction.CreatedAt, readVersion(balances, hold.Ref()))
	settled.CommittedAmount = committed
	settled.TransactionID = transaction.ID
	if err := tx.UpdateHold(ctx, settled); err != nil {
		return CommitHoldResult{}, nil, err
	}
	if err := tx.PublishHoldEvent(ctx, settled); err != nil {
		return CommitHoldResult{}, nil, err
	}
	return CommitHoldResult{Hold: settled, Transaction: transaction}, nil, nil
}

func (k bookkeeper) prepareCommit(ctx context.Context, tx domain.PostingTx, hold domain.Hold, account domain.PostingAccount, posting domain.Posting) (domain.Posting, int64, error) {
	posting.LedgerID = hold.LedgerID
	if posting.Route == nil {
		if err := posting.Validate(); err != nil {
			return domain.Posting{}, 0, err
		}
		committed, err := hold.MeasureCommit(account, posting.Legs)
		return posting, committed, err
	}
	route, err := tx.LoadRoute(ctx, hold.LedgerID, posting.Route.Code, posting.Route.Version)
	if err != nil {
		return domain.Posting{}, 0, err
	}
	call, err := hold.BindRoute(route, account, *posting.Route)
	if err != nil {
		return domain.Posting{}, 0, err
	}
	posting.Route = &call
	resolved, err := posting.ApplyRoute(route)
	if err != nil {
		return domain.Posting{}, 0, err
	}
	resolved.Route = nil
	if err = resolved.Validate(); err != nil {
		return domain.Posting{}, 0, err
	}
	committed, err := hold.MeasureRouteCommit(account, resolved.Legs)
	if err != nil {
		return domain.Posting{}, 0, err
	}
	charged, err := k.addFees(ctx, tx, resolved, call, chargeFees)
	return charged, committed, err
}

type CancelHoldInput struct {
	IdempotencyKey string
	HoldID         ids.UUID
}

type CancelHold struct {
	store  domain.PostingStore
	keeper bookkeeper
}

func NewCancelHold(store domain.PostingStore, c clock.Clock) *CancelHold {
	return &CancelHold{store: store, keeper: newBookkeeper(c)}
}

func (uc *CancelHold) Execute(ctx context.Context, in CancelHoldInput) (out HoldOutput, err error) {
	ctx, span := otel.Tracer(instrumentationName).Start(ctx, "command.cancel_hold")
	defer func() { recordOutcome(span, err) }()

	key, err := idempotency.BuildKey(CancelHoldOperation, cancelHoldHashVersion, in.IdempotencyKey, in.HoldID)
	if err != nil {
		return HoldOutput{}, err
	}
	hold, replayed, err := runIdempotent(ctx, uc.store, key, http.StatusOK, func(ctx context.Context, tx domain.PostingTx) (domain.Hold, error, error) {
		hold, lockErr := lockPendingHold(ctx, tx, in.HoldID)
		if lockErr != nil {
			return domain.Hold{}, nil, lockErr
		}
		if hold.IsExpired(uc.keeper.readNow()) {
			return uc.keeper.expireHold(ctx, tx, hold)
		}
		canceled, cancelErr := uc.keeper.cancelHold(ctx, tx, hold, domain.HoldCancelRequested)
		return canceled, nil, cancelErr
	})
	return HoldOutput{Hold: hold, Replayed: replayed}, err
}

func lockPendingHold(ctx context.Context, tx domain.PostingTx, holdID ids.UUID) (domain.Hold, error) {
	hold, err := tx.LockHold(ctx, holdID)
	if err != nil {
		return domain.Hold{}, err
	}
	if err := hold.CheckPending(); err != nil {
		return domain.Hold{}, err
	}
	return hold, nil
}

func readVersion(balances []domain.Balance, ref domain.BalanceRef) int64 {
	for _, b := range balances {
		if b.Ref == ref {
			return b.Version
		}
	}
	return 0
}
