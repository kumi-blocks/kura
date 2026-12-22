package bootstrap

import (
	"context"
	"log/slog"
	"time"

	"github.com/kumi-blocks/libs/kumi-runtime/go/app"
	pgstore "github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"

	idempotencypg "github.com/kumi-blocks/kura/internal/idempotency/postgres"
)

const (
	idempotencyPurgeComponent      = "idempotency-purge"
	idempotencyPurgeSupervisorName = "idempotency-purges"
	idempotencyPurgeInterval       = 10 * time.Minute
	idempotencyPurgeBatch          = 1000
)

type IdempotencyPurgeOptions struct {
	Scan     time.Duration
	Interval time.Duration
	Batch    int
	Logger   *slog.Logger
}

func addIdempotencyPurge(a *app.App, cfg Config, tenants tenantLister, db *pgstore.DB) {
	a.AddWorker(NewIdempotencyPurgeWorker(db, tenants, IdempotencyPurgeOptions{
		Scan: cfg.TenantScanInterval, Interval: idempotencyPurgeInterval, Batch: idempotencyPurgeBatch, Logger: a.Logger(),
	}))
}

// NewIdempotencyPurgeWorker deletes the expired idempotency keys of every tenant listed by tenants, one loop per tenant.
func NewIdempotencyPurgeWorker(db *pgstore.DB, tenants tenantLister, opts IdempotencyPurgeOptions) app.Component {
	purger := idempotencypg.NewPurger(db, opts.Batch)
	logger := opts.Logger.With("component", idempotencyPurgeComponent)
	build := func(tenant tenancy.Tenant) (func(context.Context) error, error) {
		return func(ctx context.Context) error {
			purged, err := purger.PurgeTenant(ctx, tenant)
			if purged > 0 {
				logger.InfoContext(ctx, "expired idempotency keys deleted", "tenant_id", tenant.ID.String(), "count", purged)
			}
			return err
		}, nil
	}
	return newTenantSupervisor(idempotencyPurgeSupervisorName, idempotencyPurgeComponent, tenants, opts.Scan, opts.Interval, build, opts.Logger)
}
