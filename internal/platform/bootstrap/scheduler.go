package bootstrap

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-runtime/go/app"
	pgstore "github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"

	"github.com/kumi-blocks/kura/internal/ledger/command"
	"github.com/kumi-blocks/kura/internal/ledger/scheduler"
)

const (
	schedulerComponent      = "scheduled-posting"
	schedulerSupervisorName = "scheduled-postings"
)

func addScheduler(a *app.App, cfg Config, db *pgstore.DB) error {
	if err := validateSchedulerConfig(cfg); err != nil {
		return err
	}
	tenants, err := buildRegistry(cfg, cfg.JobsDatabaseURL)
	if err != nil {
		return err
	}
	worker, err := NewSchedulerWorker(db, tenants, SchedulerOptions{
		Scan: cfg.TenantScanInterval, Interval: cfg.SchedulerInterval, Batch: cfg.SchedulerBatch, Logger: a.Logger(),
	})
	if err != nil {
		return err
	}
	a.AddWorker(worker)
	return nil
}

type SchedulerOptions struct {
	Scan     time.Duration
	Interval time.Duration
	Batch    int
	Logger   *slog.Logger
}

// NewSchedulerWorker posts the due scheduled transactions of every tenant listed by tenants, one loop per tenant (ADR-0026).
func NewSchedulerWorker(db *pgstore.DB, tenants tenantLister, opts SchedulerOptions) (app.Component, error) {
	recorder, err := scheduler.NewMetricRecorder(nil)
	if err != nil {
		return nil, err
	}
	c := clock.System()
	runner, err := scheduler.NewRunner(scheduler.Options{
		Post:     command.NewPostDueScheduledTransactions(NewPostingStore(db), c),
		Batch:    opts.Batch,
		Recorder: recorder,
		Clock:    c,
		Logger:   opts.Logger.With("component", schedulerComponent),
	})
	if err != nil {
		return nil, err
	}
	build := func(tenant tenancy.Tenant) (func(context.Context) error, error) {
		return func(ctx context.Context) error { return runner.PostTenant(ctx, tenant) }, nil
	}
	return newTenantSupervisor(schedulerSupervisorName, schedulerComponent, tenants, opts.Scan, opts.Interval, build, opts.Logger), nil
}

func validateSchedulerConfig(cfg Config) error {
	if cfg.SchedulerInterval <= 0 {
		return errors.New("KURA_SCHEDULER_INTERVAL must be positive")
	}
	if cfg.SchedulerBatch <= 0 {
		return errors.New("KURA_SCHEDULER_BATCH must be positive")
	}
	return nil
}
