package command

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"go.opentelemetry.io/otel"
)

type PostDueScheduledTransactionsInput struct {
	Limit int
}

type PostDueScheduledTransactionsOutput struct {
	Posted []domain.ScheduledTransaction
	Failed []domain.ScheduledTransaction
	// Skipped are the scheduled transactions left scheduled by an infrastructure error; the next run retries them.
	Skipped map[ids.UUID]error
	// Overdue is how long the oldest scheduled transaction still due has waited; zero when none is left.
	Overdue time.Duration
}

// PostingAdmission tells whether a request of the tenant in ctx that moves money would be admitted now. A refusal is
// the error the request would get; any other error means it cannot be told yet.
type PostingAdmission interface {
	AdmitPosting(ctx context.Context) error
}

// PostDueScheduledTransactions posts the due scheduled transactions of the tenant in ctx, one database transaction
// each (ADR-0026). A refusal, by a business rule or by the admission of the tenant (ADR 21), fails the scheduled
// transaction for good.
type PostDueScheduledTransactions struct {
	store     domain.PostingStore
	admission PostingAdmission
	keeper    bookkeeper
}

func NewPostDueScheduledTransactions(store domain.PostingStore, admission PostingAdmission, c clock.Clock) *PostDueScheduledTransactions {
	return &PostDueScheduledTransactions{store: store, admission: admission, keeper: newBookkeeper(c)}
}

func (uc *PostDueScheduledTransactions) Execute(ctx context.Context, in PostDueScheduledTransactionsInput) (out PostDueScheduledTransactionsOutput, err error) {
	ctx, span := otel.Tracer(instrumentationName).Start(ctx, "command.post_due_scheduled_transactions")
	defer func() { recordOutcome(span, err) }()

	if in.Limit <= 0 {
		return PostDueScheduledTransactionsOutput{}, fmt.Errorf("post scheduled transactions: limit %d is not positive", in.Limit)
	}
	if admitErr := uc.admission.AdmitPosting(ctx); admitErr != nil {
		if _, refused := readRefusal(admitErr); !refused {
			return out, fmt.Errorf("post scheduled transactions: %w", admitErr)
		}
	}
	now := uc.keeper.readNow()
	out.Skipped = map[ids.UUID]error{}
	var skip []ids.UUID
	for len(out.Posted)+len(out.Failed) < in.Limit {
		executed, found, postErr := uc.postNext(ctx, now, skip)
		if !found {
			if postErr != nil {
				return out, postErr
			}
			break
		}
		switch {
		case postErr != nil:
			out.Skipped[executed.ID] = postErr
			skip = append(skip, executed.ID)
		case executed.Status == domain.ScheduledTransactionPosted:
			out.Posted = append(out.Posted, executed)
		default:
			out.Failed = append(out.Failed, executed)
		}
	}
	out.Overdue, err = uc.measureOverdue(ctx, now)
	return out, err
}

func (uc *PostDueScheduledTransactions) postNext(ctx context.Context, now time.Time, skip []ids.UUID) (domain.ScheduledTransaction, bool, error) {
	var (
		locked, executed domain.ScheduledTransaction
		found            bool
	)
	err := uc.store.RunInTx(ctx, func(ctx context.Context, tx domain.PostingTx) error {
		found, locked, executed = false, domain.ScheduledTransaction{}, domain.ScheduledTransaction{}
		scheduled, ok, err := tx.LockNextDueScheduledTransaction(ctx, now, skip)
		if err != nil || !ok {
			return err
		}
		found, locked = true, scheduled
		executed, err = uc.execute(ctx, tx, scheduled)
		return err
	})
	if err != nil && found {
		return locked, true, err
	}
	return executed, found, err
}

func (uc *PostDueScheduledTransactions) execute(ctx context.Context, tx domain.PostingTx, scheduled domain.ScheduledTransaction) (domain.ScheduledTransaction, error) {
	var transaction domain.Transaction
	postErr := uc.admission.AdmitPosting(ctx)
	if postErr == nil {
		postErr = tx.RunInSavepoint(ctx, func(ctx context.Context) error {
			var err error
			transaction, _, err = uc.keeper.post(ctx, tx, postingDraft{
				posting:   scheduled.Posting,
				kind:      domain.TransactionTypePosting,
				scheduled: scheduled.ID,
			})
			return err
		})
	}
	var executed domain.ScheduledTransaction
	switch refusal, refused := readRefusal(postErr); {
	case postErr == nil:
		executed = scheduled.MarkPosted(transaction.ID, transaction.CreatedAt)
	case refused:
		executed = scheduled.MarkFailed(refusal, uc.keeper.readNow())
	default:
		return domain.ScheduledTransaction{}, postErr
	}
	if err := tx.UpdateScheduledTransaction(ctx, executed); err != nil {
		return domain.ScheduledTransaction{}, err
	}
	if err := tx.PublishScheduledTransactionEvent(ctx, executed); err != nil {
		return domain.ScheduledTransaction{}, err
	}
	return executed, nil
}

func readRefusal(err error) (*errs.Error, bool) {
	refusal, ok := errs.As(err)
	if !ok || refusal.Definition().Status >= http.StatusInternalServerError {
		return nil, false
	}
	return refusal, true
}

func (uc *PostDueScheduledTransactions) measureOverdue(ctx context.Context, now time.Time) (time.Duration, error) {
	var oldest *time.Time
	err := uc.store.RunInTx(ctx, func(ctx context.Context, tx domain.PostingTx) error {
		var readErr error
		oldest, readErr = tx.ReadOldestDueExecution(ctx, now)
		return readErr
	})
	if err != nil {
		return 0, errors.Join(errors.New("post scheduled transactions: measure overdue"), err)
	}
	if oldest == nil {
		return 0, nil
	}
	return now.Sub(*oldest), nil
}
