package bootstrap

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/kumi-labs/kumi-core/go/ids"
	"github.com/kumi-labs/kumi-events/go/relay"
	"github.com/kumi-labs/kumi-runtime/go/app"
	"github.com/kumi-labs/kumi-store/go/postgres"
	"github.com/kumi-labs/kumi-tenancy/go/tenancy"
)

const relaySupervisorName = "outbox-relays"

type tenantLister interface {
	ListTenants(ctx context.Context) ([]tenancy.Tenant, error)
}

// relaySupervisor runs one outbox relay loop per tenant and starts a loop for every tenant that shows up
// in the registry later, so a tenant provisioned at runtime gets its events relayed without a restart.
type relaySupervisor struct {
	tenants  tenantLister
	db       *postgres.DB
	producer relay.Producer
	scan     time.Duration
	logger   *slog.Logger

	running map[ids.UUID]bool
}

func newRelaySupervisor(tenants tenantLister, db *postgres.DB, producer relay.Producer, scan time.Duration, logger *slog.Logger) *relaySupervisor {
	return &relaySupervisor{tenants: tenants, db: db, producer: producer, scan: scan, logger: logger.With("component", relaySupervisorName), running: map[ids.UUID]bool{}}
}

func (s *relaySupervisor) Name() string { return relaySupervisorName }

func (s *relaySupervisor) Run(ctx context.Context) error {
	var wg sync.WaitGroup
	defer wg.Wait()
	ticker := time.NewTicker(s.scan)
	defer ticker.Stop()
	for {
		s.startNewTenants(ctx, &wg)
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (s *relaySupervisor) startNewTenants(ctx context.Context, wg *sync.WaitGroup) {
	tenants, err := s.tenants.ListTenants(ctx)
	if err != nil {
		if ctx.Err() == nil {
			s.logger.WarnContext(ctx, "list tenants failed", "error", err)
		}
		return
	}
	for _, tenant := range tenants {
		if s.running[tenant.ID] {
			continue
		}
		r, err := relay.New(relay.NewPostgresSource(s.db, tenant), s.producer, relay.Config{Source: eventSource, Logger: s.logger})
		if err != nil {
			s.logger.ErrorContext(ctx, "start outbox relay failed", "tenant_id", tenant.ID.String(), "error", err)
			continue
		}
		s.running[tenant.ID] = true
		loop := app.NewPollingLoop("outbox-relay-"+tenant.Resources.Schema, relayInterval, s.logger, r.RelayPending)
		wg.Go(func() {
			if err := loop.Run(ctx); err != nil {
				s.logger.ErrorContext(ctx, "outbox relay stopped", "tenant_id", tenant.ID.String(), "error", err)
			}
		})
		s.logger.InfoContext(ctx, "outbox relay started", "tenant_id", tenant.ID.String(), "db_schema", tenant.Resources.Schema)
	}
}
