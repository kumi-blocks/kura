package bootstrap

import (
	"context"
	"log/slog"
	"time"

	"github.com/kumi-blocks/libs/kumi-events/go/inbox"
	"github.com/kumi-blocks/libs/kumi-runtime/go/app"
	pgstore "github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

const (
	inboxCleanupComponent      = "inbox-cleanup"
	inboxCleanupSupervisorName = "inbox-cleanups"
	inboxCleanupInterval       = time.Hour
)

// NewInboxCleanupWorker forgets the events of every tenant that no replay can bring back, one loop per tenant. It runs
// with the projector, on the read database and the role that recorded them.
func NewInboxCleanupWorker(readDB *pgstore.DB, tenants tenantLister, scan, interval time.Duration, logger *slog.Logger) app.Component {
	events := inbox.New(readDB)
	build := func(tenant tenancy.Tenant) (func(context.Context) error, error) {
		return func(ctx context.Context) error {
			now := time.Now()
			deleted, err := events.DeleteProcessedBefore(tenancy.WithTenant(ctx, tenant), now.Add(-inbox.MinRetention), now)
			if deleted > 0 {
				logger.InfoContext(ctx, "old inbox rows deleted", "component", inboxCleanupComponent, "tenant_id", tenant.ID.String(), "count", deleted)
			}
			return err
		}, nil
	}
	return newTenantSupervisor(inboxCleanupSupervisorName, inboxCleanupComponent, tenants, scan, interval, build, logger)
}
