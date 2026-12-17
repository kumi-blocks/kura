// Package expiry runs the hold expiry of one tenant on every tick of the holds worker (ADR-0018).
package expiry

import (
	"context"
	"errors"
	"log/slog"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"

	"github.com/kumi-blocks/kura/internal/ledger/command"
	"github.com/kumi-blocks/kura/internal/platform/eventactor"
)

type Options struct {
	Expire   *command.ExpireHolds
	Batch    int
	Recorder *MetricRecorder
	Clock    clock.Clock
	Logger   *slog.Logger
}

type Runner struct {
	expire   *command.ExpireHolds
	batch    int
	recorder *MetricRecorder
	clock    clock.Clock
	logger   *slog.Logger
}

func NewRunner(opts Options) (*Runner, error) {
	if opts.Expire == nil || opts.Recorder == nil || opts.Clock == nil || opts.Logger == nil {
		return nil, errors.New("expiry: expire, recorder, clock and logger are required")
	}
	if opts.Batch <= 0 {
		return nil, errors.New("expiry: batch must be positive")
	}
	return &Runner{expire: opts.Expire, batch: opts.Batch, recorder: opts.Recorder, clock: opts.Clock, logger: opts.Logger}, nil
}

// ExpireTenant expires the due holds of tenant, at most one batch per call.
func (r *Runner) ExpireTenant(ctx context.Context, tenant tenancy.Tenant) error {
	ctx = eventactor.WithJob(tenancy.WithTenant(ctx, tenant), eventactor.JobHoldExpiry)
	tenantID := tenant.ID.String()
	out, err := r.expire.Execute(ctx, command.ExpireHoldsInput{Limit: r.batch})
	if len(out.Expired) > 0 {
		r.recorder.RecordExpired(ctx, tenantID, len(out.Expired))
		r.logger.InfoContext(ctx, "holds expired", "tenant_id", tenant.ID.String(), "count", len(out.Expired))
	}
	for holdID, holdErr := range out.Failed {
		r.logger.ErrorContext(ctx, "expire hold failed", "tenant_id", tenant.ID.String(), "hold_id", holdID.String(), "error", holdErr)
	}
	if err != nil {
		return err
	}
	r.recorder.RecordOverdue(ctx, tenantID, out.Overdue)
	if len(out.Failed) == 0 {
		r.recorder.RecordSuccess(ctx, tenantID, r.clock.Now())
	}
	return nil
}
