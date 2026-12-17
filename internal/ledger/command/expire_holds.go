package command

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"go.opentelemetry.io/otel"
)

type ExpireHoldsInput struct {
	Limit int
}

type ExpireHoldsOutput struct {
	Expired []domain.Hold
	Failed  map[ids.UUID]error
	// Overdue is how long the oldest hold still pending past its deadline has waited; zero when none is left.
	Overdue time.Duration
}

// ExpireHolds cancels the pending holds of the tenant in ctx whose deadline has passed, one transaction per
// hold. A hold locked by a commit or cancel in flight is skipped and picked up by the next run.
type ExpireHolds struct {
	store  domain.PostingStore
	keeper bookkeeper
}

func NewExpireHolds(store domain.PostingStore, c clock.Clock) *ExpireHolds {
	return &ExpireHolds{store: store, keeper: newBookkeeper(c)}
}

func (uc *ExpireHolds) Execute(ctx context.Context, in ExpireHoldsInput) (out ExpireHoldsOutput, err error) {
	ctx, span := otel.Tracer(instrumentationName).Start(ctx, "command.expire_holds")
	defer func() { recordOutcome(span, err) }()

	if in.Limit <= 0 {
		return ExpireHoldsOutput{}, fmt.Errorf("expire holds: limit %d is not positive", in.Limit)
	}
	now := uc.keeper.readNow()
	out.Failed = map[ids.UUID]error{}
	var skip []ids.UUID
	for len(out.Expired) < in.Limit {
		hold, found, expireErr := uc.expireNext(ctx, now, skip)
		if !found {
			if expireErr != nil {
				return out, expireErr
			}
			break
		}
		if expireErr != nil {
			out.Failed[hold.ID] = expireErr
			skip = append(skip, hold.ID)
			continue
		}
		out.Expired = append(out.Expired, hold)
	}
	out.Overdue, err = uc.measureOverdue(ctx, now)
	return out, err
}

func (uc *ExpireHolds) expireNext(ctx context.Context, now time.Time, skip []ids.UUID) (domain.Hold, bool, error) {
	var (
		locked, expired domain.Hold
		found           bool
	)
	err := uc.store.RunInTx(ctx, func(ctx context.Context, tx domain.PostingTx) error {
		hold, ok, err := tx.LockNextExpiredHold(ctx, now, skip)
		if err != nil || !ok {
			return err
		}
		found, locked = true, hold
		expired, err = uc.keeper.cancelHold(ctx, tx, hold, domain.HoldCancelExpired)
		return err
	})
	if err != nil && found {
		return locked, true, err
	}
	return expired, found, err
}

func (uc *ExpireHolds) measureOverdue(ctx context.Context, now time.Time) (time.Duration, error) {
	var oldest *time.Time
	err := uc.store.RunInTx(ctx, func(ctx context.Context, tx domain.PostingTx) error {
		var readErr error
		oldest, readErr = tx.ReadOldestExpiry(ctx, now)
		return readErr
	})
	if err != nil {
		return 0, errors.Join(errors.New("expire holds: measure overdue"), err)
	}
	if oldest == nil {
		return 0, nil
	}
	return now.Sub(*oldest), nil
}
