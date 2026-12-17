package closing

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"

	"github.com/kumi-blocks/kura/internal/ledger/domain"
)

const instrumentationName = "github.com/kumi-blocks/kura/internal/ledger/closing"

// Ledger is what the close needs of a ledger: its days are civil days in Timezone, from the one it was created on.
type Ledger struct {
	ID        ids.UUID
	Timezone  string
	CreatedAt time.Time
}

type Store interface {
	RunInTx(ctx context.Context, fn func(ctx context.Context, tx Tx) error) error
}

// Tx reads the truth of one tenant and writes its closes, in one database transaction.
type Tx interface {
	ListLedgers(ctx context.Context) ([]Ledger, error)
	ReadLastClosedDay(ctx context.Context, ledgerID ids.UUID) (*time.Time, error)
	TryLockLedger(ctx context.Context, ledgerID ids.UUID) (bool, error)
	ReadActivity(ctx context.Context, ledgerID ids.UUID, startsAt, endsAt time.Time) (Activity, error)
	ReadPreviousCloses(ctx context.Context, ledgerID ids.UUID, day time.Time, refs []domain.BalanceRef) ([]Closing, error)
	// SaveDailyClose stores the report; false when the day was already closed.
	SaveDailyClose(ctx context.Context, report Report) (bool, error)
	PublishDailyClose(ctx context.Context, report Report) error
}

type CloseDaysOutput struct {
	Closed []Report
	Failed map[ids.UUID]error
	// Lag is how long the most late ledger has been due for its next close; zero when every ledger is up to date.
	Lag time.Duration
}

// CloseDays closes, for every ledger of the tenant in ctx, each day that ended at least delay ago and is not
// closed yet, oldest first, one transaction per day.
type CloseDays struct {
	store Store
	clock clock.Clock
	delay time.Duration
}

func NewCloseDays(store Store, c clock.Clock, delay time.Duration) *CloseDays {
	return &CloseDays{store: store, clock: c, delay: delay}
}

type dayOutcome struct {
	report *Report
	lag    time.Duration
}

var errAlreadyClosed = errors.New("closing: day already closed")

func (uc *CloseDays) Execute(ctx context.Context) (out CloseDaysOutput, err error) {
	ctx, span := otel.Tracer(instrumentationName).Start(ctx, "closing.close_days")
	defer func() {
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
		span.End()
	}()

	now := uc.clock.Now().UTC()
	var ledgers []Ledger
	if err := uc.store.RunInTx(ctx, func(ctx context.Context, tx Tx) error {
		var listErr error
		ledgers, listErr = tx.ListLedgers(ctx)
		return listErr
	}); err != nil {
		return CloseDaysOutput{}, fmt.Errorf("closing: list ledgers: %w", err)
	}
	out.Failed = map[ids.UUID]error{}
	for _, ledger := range ledgers {
		closed, lag, closeErr := uc.closeLedger(ctx, ledger, now)
		out.Closed = append(out.Closed, closed...)
		out.Lag = max(out.Lag, lag)
		if closeErr != nil {
			out.Failed[ledger.ID] = closeErr
		}
	}
	return out, nil
}

func (uc *CloseDays) closeLedger(ctx context.Context, ledger Ledger, now time.Time) ([]Report, time.Duration, error) {
	loc, err := time.LoadLocation(ledger.Timezone)
	if err != nil {
		return nil, 0, fmt.Errorf("closing: ledger %s has timezone %q: %w", ledger.ID, ledger.Timezone, err)
	}
	var closed []Report
	for {
		outcome, err := uc.closeNextDay(ctx, ledger, loc, now)
		if err != nil || outcome.report == nil {
			return closed, outcome.lag, err
		}
		closed = append(closed, *outcome.report)
	}
}

func (uc *CloseDays) closeNextDay(ctx context.Context, ledger Ledger, loc *time.Location, now time.Time) (dayOutcome, error) {
	var outcome dayOutcome
	err := uc.store.RunInTx(ctx, func(ctx context.Context, tx Tx) error {
		outcome = dayOutcome{}
		last, err := tx.ReadLastClosedDay(ctx, ledger.ID)
		if err != nil {
			return err
		}
		day := ReadDayOf(ledger.CreatedAt, loc)
		if last != nil {
			day = AddDays(*last, 1)
		}
		startsAt, endsAt := ComputeDayBounds(day, loc)
		dueAt := endsAt.Add(uc.delay)
		if now.Before(dueAt) {
			return nil
		}
		outcome.lag = now.Sub(dueAt)
		locked, err := tx.TryLockLedger(ctx, ledger.ID)
		if err != nil || !locked {
			return err
		}
		report, err := uc.buildDay(ctx, tx, DayInput{
			LedgerID: ledger.ID, Day: day, Timezone: ledger.Timezone, StartsAt: startsAt, EndsAt: endsAt, ClosedAt: now,
		})
		if err != nil {
			return err
		}
		saved, err := tx.SaveDailyClose(ctx, report)
		if err != nil {
			return err
		}
		if !saved {
			return errAlreadyClosed
		}
		if err := tx.PublishDailyClose(ctx, report); err != nil {
			return err
		}
		outcome.report = &report
		return nil
	})
	if errors.Is(err, errAlreadyClosed) {
		return dayOutcome{lag: outcome.lag}, nil
	}
	if err != nil {
		return dayOutcome{lag: outcome.lag}, fmt.Errorf("closing: ledger %s: %w", ledger.ID, err)
	}
	return outcome, nil
}

func (uc *CloseDays) buildDay(ctx context.Context, tx Tx, in DayInput) (Report, error) {
	activity, err := tx.ReadActivity(ctx, in.LedgerID, in.StartsAt, in.EndsAt)
	if err != nil {
		return Report{}, err
	}
	in.Activity = activity
	in.Previous, err = tx.ReadPreviousCloses(ctx, in.LedgerID, in.Day, listMovedRefs(activity.Operations))
	if err != nil {
		return Report{}, err
	}
	return BuildReport(in), nil
}

func listMovedRefs(operations []Operation) []domain.BalanceRef {
	seen := map[domain.BalanceRef]bool{}
	refs := make([]domain.BalanceRef, 0)
	for _, o := range operations {
		if !seen[o.Ref] {
			seen[o.Ref] = true
			refs = append(refs, o.Ref)
		}
	}
	return refs
}
