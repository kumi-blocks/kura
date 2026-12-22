package command

import (
	"context"
	"net/http"
	"time"

	"github.com/kumi-blocks/kura/internal/idempotency"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"go.opentelemetry.io/otel"
)

const (
	CreateScheduledTransactionOperation   = "POST /v1/scheduled-transactions"
	createScheduledTransactionHashVersion = "kura.create_scheduled_transaction.v1\n"
	CancelScheduledTransactionOperation   = "POST /v1/scheduled-transactions/{scheduled_transaction_id}/cancel"
	cancelScheduledTransactionHashVersion = "kura.cancel_scheduled_transaction.v1\n"
)

type CreateScheduledTransactionInput struct {
	IdempotencyKey string
	ExecuteAt      time.Time
	Posting        domain.Posting
}

type scheduleRequest struct {
	ExecuteAt time.Time
	Posting   domain.Posting
}

type ScheduledTransactionOutput struct {
	ScheduledTransaction domain.ScheduledTransaction
	Replayed             bool
}

type CreateScheduledTransaction struct {
	store  domain.PostingStore
	keeper bookkeeper
}

func NewCreateScheduledTransaction(store domain.PostingStore, c clock.Clock) *CreateScheduledTransaction {
	return &CreateScheduledTransaction{store: store, keeper: newBookkeeper(c)}
}

func (uc *CreateScheduledTransaction) Execute(ctx context.Context, in CreateScheduledTransactionInput) (out ScheduledTransactionOutput, err error) {
	ctx, span := otel.Tracer(instrumentationName).Start(ctx, "command.create_scheduled_transaction")
	defer func() { recordOutcome(span, err) }()

	key, err := idempotency.BuildKey(CreateScheduledTransactionOperation, createScheduledTransactionHashVersion, in.IdempotencyKey,
		scheduleRequest{ExecuteAt: in.ExecuteAt, Posting: in.Posting})
	if err != nil {
		return ScheduledTransactionOutput{}, err
	}
	scheduled, replayed, err := runIdempotent(ctx, uc.store, key, http.StatusCreated,
		func(ctx context.Context, tx domain.PostingTx) (domain.ScheduledTransaction, error, error) {
			scheduled, scheduleErr := uc.schedule(ctx, tx, in)
			return scheduled, nil, scheduleErr
		})
	return ScheduledTransactionOutput{ScheduledTransaction: scheduled, Replayed: replayed}, err
}

func (uc *CreateScheduledTransaction) schedule(ctx context.Context, tx domain.PostingTx, in CreateScheduledTransactionInput) (domain.ScheduledTransaction, error) {
	now := uc.keeper.readNow()
	if err := domain.CheckExecuteAt(in.ExecuteAt, now); err != nil {
		return domain.ScheduledTransaction{}, err
	}
	if _, _, err := uc.keeper.preparePosting(ctx, tx, in.Posting, assessFees); err != nil {
		return domain.ScheduledTransaction{}, err
	}
	scheduled := domain.ScheduledTransaction{
		ID:        uc.keeper.ids.MustNewV7(),
		Status:    domain.ScheduledTransactionScheduled,
		ExecuteAt: in.ExecuteAt,
		Posting:   in.Posting,
		Version:   1,
		CreatedAt: now,
	}
	if err := tx.InsertScheduledTransaction(ctx, scheduled); err != nil {
		return domain.ScheduledTransaction{}, err
	}
	if err := tx.PublishScheduledTransactionEvent(ctx, scheduled); err != nil {
		return domain.ScheduledTransaction{}, err
	}
	return scheduled, nil
}

type CancelScheduledTransactionInput struct {
	IdempotencyKey         string
	ScheduledTransactionID ids.UUID
}

type CancelScheduledTransaction struct {
	store  domain.PostingStore
	keeper bookkeeper
}

func NewCancelScheduledTransaction(store domain.PostingStore, c clock.Clock) *CancelScheduledTransaction {
	return &CancelScheduledTransaction{store: store, keeper: newBookkeeper(c)}
}

func (uc *CancelScheduledTransaction) Execute(ctx context.Context, in CancelScheduledTransactionInput) (out ScheduledTransactionOutput, err error) {
	ctx, span := otel.Tracer(instrumentationName).Start(ctx, "command.cancel_scheduled_transaction")
	defer func() { recordOutcome(span, err) }()

	if in.IdempotencyKey == "" {
		err = uc.store.RunInTx(ctx, func(ctx context.Context, tx domain.PostingTx) error {
			canceled, cancelErr := uc.cancel(ctx, tx, in.ScheduledTransactionID)
			out.ScheduledTransaction = canceled
			return cancelErr
		})
		if err != nil {
			return ScheduledTransactionOutput{}, err
		}
		return out, nil
	}
	key, err := idempotency.BuildKey(CancelScheduledTransactionOperation, cancelScheduledTransactionHashVersion, in.IdempotencyKey, in.ScheduledTransactionID)
	if err != nil {
		return ScheduledTransactionOutput{}, err
	}
	canceled, replayed, err := runIdempotent(ctx, uc.store, key, http.StatusOK, func(ctx context.Context, tx domain.PostingTx) (domain.ScheduledTransaction, error, error) {
		canceled, cancelErr := uc.cancel(ctx, tx, in.ScheduledTransactionID)
		return canceled, nil, cancelErr
	})
	return ScheduledTransactionOutput{ScheduledTransaction: canceled, Replayed: replayed}, err
}

func (uc *CancelScheduledTransaction) cancel(ctx context.Context, tx domain.PostingTx, id ids.UUID) (domain.ScheduledTransaction, error) {
	scheduled, err := tx.LockScheduledTransaction(ctx, id)
	if err != nil {
		return domain.ScheduledTransaction{}, err
	}
	if err := scheduled.CheckScheduled(); err != nil {
		return domain.ScheduledTransaction{}, err
	}
	canceled := scheduled.Cancel(uc.keeper.readNow())
	if err := tx.UpdateScheduledTransaction(ctx, canceled); err != nil {
		return domain.ScheduledTransaction{}, err
	}
	return canceled, tx.PublishScheduledTransactionEvent(ctx, canceled)
}
