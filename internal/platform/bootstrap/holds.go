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
	"github.com/kumi-blocks/kura/internal/ledger/expiry"
)

const (
	holdExpiryComponent      = "hold-expiry"
	holdExpirySupervisorName = "hold-expiries"
)

func addHoldExpiry(a *app.App, cfg Config, db *pgstore.DB) error {
	if err := validateHoldExpiryConfig(cfg); err != nil {
		return err
	}
	tenants, err := buildRegistry(cfg, cfg.JobsDatabaseURL)
	if err != nil {
		return err
	}
	worker, err := NewHoldExpiryWorker(db, tenants, HoldExpiryOptions{
		Scan: cfg.TenantScanInterval, Interval: cfg.HoldExpiryInterval, Batch: cfg.HoldExpiryBatch, Logger: a.Logger(),
	})
	if err != nil {
		return err
	}
	a.AddWorker(worker)
	return nil
}

type HoldExpiryOptions struct {
	Scan     time.Duration
	Interval time.Duration
	Batch    int
	Logger   *slog.Logger
}

// NewHoldExpiryWorker runs the hold expiry of every tenant listed by tenants, one loop per tenant (ADR-0018).
func NewHoldExpiryWorker(db *pgstore.DB, tenants tenantLister, opts HoldExpiryOptions) (app.Component, error) {
	recorder, err := expiry.NewMetricRecorder(nil)
	if err != nil {
		return nil, err
	}
	c := clock.System()
	runner, err := expiry.NewRunner(expiry.Options{
		Expire:   command.NewExpireHolds(NewPostingStore(db), c),
		Batch:    opts.Batch,
		Recorder: recorder,
		Clock:    c,
		Logger:   opts.Logger.With("component", holdExpiryComponent),
	})
	if err != nil {
		return nil, err
	}
	build := func(tenant tenancy.Tenant) (func(context.Context) error, error) {
		return func(ctx context.Context) error { return runner.ExpireTenant(ctx, tenant) }, nil
	}
	return newTenantSupervisor(holdExpirySupervisorName, holdExpiryComponent, tenants, opts.Scan, opts.Interval, build, opts.Logger), nil
}

func validateHoldExpiryConfig(cfg Config) error {
	if cfg.HoldExpiryInterval <= 0 {
		return errors.New("KURA_HOLD_EXPIRY_INTERVAL must be positive")
	}
	if cfg.HoldExpiryBatch <= 0 {
		return errors.New("KURA_HOLD_EXPIRY_BATCH must be positive")
	}
	return nil
}
