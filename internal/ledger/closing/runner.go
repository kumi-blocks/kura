package closing

import (
	"context"
	"errors"
	"log/slog"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"

	"github.com/kumi-blocks/kura/internal/platform/eventactor"
)

type Options struct {
	Close    *CloseDays
	Recorder *MetricRecorder
	Clock    clock.Clock
	Logger   *slog.Logger
}

type Runner struct {
	close    *CloseDays
	recorder *MetricRecorder
	clock    clock.Clock
	logger   *slog.Logger
}

func NewRunner(opts Options) (*Runner, error) {
	if opts.Close == nil || opts.Recorder == nil || opts.Clock == nil || opts.Logger == nil {
		return nil, errors.New("closing: close, recorder, clock and logger are required")
	}
	return &Runner{close: opts.Close, recorder: opts.Recorder, clock: opts.Clock, logger: opts.Logger}, nil
}

// CloseTenant closes the due days of every ledger of tenant.
func (r *Runner) CloseTenant(ctx context.Context, tenant tenancy.Tenant) error {
	ctx = eventactor.WithJob(tenancy.WithTenant(ctx, tenant), eventactor.JobDailyClose)
	tenantID := tenant.ID.String()
	out, err := r.close.Execute(ctx)
	if err != nil {
		return err
	}
	unbalanced := 0
	for _, report := range out.Closed {
		attrs := []any{"tenant_id", tenant.ID.String(), "ledger_id", report.LedgerID.String(), "day", FormatDay(report.Day)}
		if report.Status == StatusUnbalanced {
			unbalanced++
			r.logger.WarnContext(ctx, "daily close unbalanced", append(attrs, "discrepancies", len(report.Discrepancies))...)
			continue
		}
		r.logger.InfoContext(ctx, "daily close balanced", append(attrs, "balances", len(report.Balances))...)
	}
	r.recorder.RecordUnbalanced(ctx, tenantID, unbalanced)
	for ledgerID, closeErr := range out.Failed {
		r.logger.ErrorContext(ctx, "daily close failed", "tenant_id", tenant.ID.String(), "ledger_id", ledgerID.String(), "error", closeErr)
	}
	r.recorder.RecordLag(ctx, tenantID, out.Lag)
	if len(out.Failed) == 0 {
		r.recorder.RecordSuccess(ctx, tenantID, r.clock.Now())
	}
	return nil
}
