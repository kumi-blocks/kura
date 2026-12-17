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

	catalogpg "github.com/kumi-blocks/kura/internal/catalog/adapters/postgres"
	ledgerpg "github.com/kumi-blocks/kura/internal/ledger/adapters/postgres"
	"github.com/kumi-blocks/kura/internal/ledger/closing"
)

const (
	dailyCloseComponent      = "daily-close"
	dailyCloseSupervisorName = "daily-closes"
)

func addDailyCloses(a *app.App, cfg Config, db *pgstore.DB) error {
	if err := validateClosingConfig(cfg); err != nil {
		return err
	}
	tenants, err := buildRegistry(cfg, cfg.JobsDatabaseURL)
	if err != nil {
		return err
	}
	worker, err := NewDailyCloseWorker(db, tenants, DailyCloseOptions{
		Scan: cfg.TenantScanInterval, Interval: cfg.ClosingInterval, Delay: cfg.ClosingDelay, Timeout: cfg.ClosingTimeout, Logger: a.Logger(),
	})
	if err != nil {
		return err
	}
	a.AddWorker(worker)
	return nil
}

type DailyCloseOptions struct {
	Scan     time.Duration
	Interval time.Duration
	Delay    time.Duration
	Timeout  time.Duration
	Clock    clock.Clock
	Logger   *slog.Logger
}

// NewDailyCloseStore reads the truth of a tenant's ledgers to close their days (ADR-0026).
func NewDailyCloseStore(db *pgstore.DB, timeout time.Duration) *ledgerpg.DailyCloseStore {
	return ledgerpg.NewDailyCloseStore(db, catalogpg.NewClosingRules(), timeout)
}

// NewDailyCloseRunner closes the due days of the ledgers of one tenant per call.
func NewDailyCloseRunner(db *pgstore.DB, opts DailyCloseOptions) (*closing.Runner, error) {
	recorder, err := closing.NewMetricRecorder(nil)
	if err != nil {
		return nil, err
	}
	c := opts.Clock
	if c == nil {
		c = clock.System()
	}
	return closing.NewRunner(closing.Options{
		Close:    closing.NewCloseDays(NewDailyCloseStore(db, opts.Timeout), c, opts.Delay),
		Recorder: recorder,
		Clock:    c,
		Logger:   opts.Logger.With("component", dailyCloseComponent),
	})
}

// NewDailyCloseWorker closes the days of every tenant listed by tenants, one loop per tenant (ADR-0026).
func NewDailyCloseWorker(db *pgstore.DB, tenants tenantLister, opts DailyCloseOptions) (app.Component, error) {
	runner, err := NewDailyCloseRunner(db, opts)
	if err != nil {
		return nil, err
	}
	build := func(tenant tenancy.Tenant) (func(context.Context) error, error) {
		return func(ctx context.Context) error { return runner.CloseTenant(ctx, tenant) }, nil
	}
	return newTenantSupervisor(dailyCloseSupervisorName, dailyCloseComponent, tenants, opts.Scan, opts.Interval, build, opts.Logger), nil
}

func validateClosingConfig(cfg Config) error {
	if cfg.ClosingInterval <= 0 {
		return errors.New("KURA_CLOSING_INTERVAL must be positive")
	}
	if cfg.ClosingDelay < 0 {
		return errors.New("KURA_CLOSING_DELAY must not be negative")
	}
	if cfg.ClosingTimeout <= 0 {
		return errors.New("KURA_CLOSING_TIMEOUT must be positive")
	}
	return nil
}
