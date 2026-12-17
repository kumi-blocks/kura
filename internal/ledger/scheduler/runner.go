// Package scheduler posts the due scheduled transactions of one tenant on every tick of the scheduler worker (ADR-0026).
package scheduler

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
	Post     *command.PostDueScheduledTransactions
	Batch    int
	Recorder *MetricRecorder
	Clock    clock.Clock
	Logger   *slog.Logger
}

type Runner struct {
	post     *command.PostDueScheduledTransactions
	batch    int
	recorder *MetricRecorder
	clock    clock.Clock
	logger   *slog.Logger
}

func NewRunner(opts Options) (*Runner, error) {
	if opts.Post == nil || opts.Recorder == nil || opts.Clock == nil || opts.Logger == nil {
		return nil, errors.New("scheduler: post, recorder, clock and logger are required")
	}
	if opts.Batch <= 0 {
		return nil, errors.New("scheduler: batch must be positive")
	}
	return &Runner{post: opts.Post, batch: opts.Batch, recorder: opts.Recorder, clock: opts.Clock, logger: opts.Logger}, nil
}

// PostTenant posts the due scheduled transactions of tenant, at most one batch per call.
func (r *Runner) PostTenant(ctx context.Context, tenant tenancy.Tenant) error {
	ctx = eventactor.WithJob(tenancy.WithTenant(ctx, tenant), eventactor.JobScheduler)
	tenantID := tenant.ID.String()
	out, err := r.post.Execute(ctx, command.PostDueScheduledTransactionsInput{Limit: r.batch})
	if len(out.Posted) > 0 {
		r.recorder.RecordExecuted(ctx, tenantID, outcomePosted, len(out.Posted))
		r.logger.InfoContext(ctx, "scheduled transactions posted", "tenant_id", tenant.ID.String(), "count", len(out.Posted))
	}
	if len(out.Failed) > 0 {
		r.recorder.RecordExecuted(ctx, tenantID, outcomeFailed, len(out.Failed))
	}
	for _, failed := range out.Failed {
		r.logger.WarnContext(ctx, "scheduled transaction failed", "tenant_id", tenant.ID.String(),
			"scheduled_transaction_id", failed.ID.String(), "code", string(failed.FailureCode), "detail", failed.FailureDetail)
	}
	for id, postErr := range out.Skipped {
		r.logger.ErrorContext(ctx, "post scheduled transaction failed", "tenant_id", tenant.ID.String(),
			"scheduled_transaction_id", id.String(), "error", postErr)
	}
	if err != nil {
		return err
	}
	r.recorder.RecordOverdue(ctx, tenantID, out.Overdue)
	if len(out.Skipped) == 0 {
		r.recorder.RecordSuccess(ctx, tenantID, r.clock.Now())
	}
	return nil
}
