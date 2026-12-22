package bootstrap

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/relay"
	"github.com/kumi-blocks/libs/kumi-runtime/go/app"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

const relaySupervisorName = "outbox-relays"

// tenantLister is the tenant registry: every tenant in any status, until its tombstone (ADR 21 section 3).
type tenantLister interface {
	ListTenants() []tenancy.Tenant
}

// tenantLoop builds the work one tenant's polling loop runs on every tick.
type tenantLoop func(tenant tenancy.Tenant) (func(context.Context) error, error)

// tenantSupervisor runs one polling loop per tenant and starts a loop for every tenant that shows up in the
// registry later, so a tenant created at runtime is served without a restart. It skips the tenants without a ledger here.
type tenantSupervisor struct {
	name     string
	loopName string
	tenants  tenantLister
	scan     time.Duration
	interval time.Duration
	build    tenantLoop
	logger   *slog.Logger

	running map[ids.UUID]bool
}

func newTenantSupervisor(name, loopName string, tenants tenantLister, scan, interval time.Duration, build tenantLoop, logger *slog.Logger) *tenantSupervisor {
	return &tenantSupervisor{
		name: name, loopName: loopName, tenants: tenants, scan: scan, interval: interval, build: build,
		logger: logger.With("component", name), running: map[ids.UUID]bool{},
	}
}

func newRelaySupervisor(tenants tenantLister, db *postgres.DB, producer relay.Producer, scan time.Duration, logger *slog.Logger) *tenantSupervisor {
	build := func(tenant tenancy.Tenant) (func(context.Context) error, error) {
		r, err := relay.New(relay.NewPostgresSource(db, tenant), producer, relay.Config{Source: eventSource, Logger: logger.With("component", relaySupervisorName)})
		if err != nil {
			return nil, err
		}
		return r.RelayPending, nil
	}
	return newTenantSupervisor(relaySupervisorName, "outbox-relay", tenants, scan, relayInterval, build, logger)
}

// hasLedgerHere is false for the account of a BYOC customer, whose Kura runs in their installation, and for the tenant
// of Kumi itself (ADR 41 section 7). In that installation the tenants file has no kind, so the same tenant counts there.
func hasLedgerHere(tenant tenancy.Tenant) bool {
	return tenant.Kind != tenancy.KindBYOC && tenant.Kind != tenancy.KindPlatform
}

func (s *tenantSupervisor) Name() string { return s.name }

func (s *tenantSupervisor) Run(ctx context.Context) error {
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

func (s *tenantSupervisor) startNewTenants(ctx context.Context, wg *sync.WaitGroup) {
	for _, tenant := range s.tenants.ListTenants() {
		if s.running[tenant.ID] || !hasLedgerHere(tenant) {
			continue
		}
		fn, err := s.build(tenant)
		if err != nil {
			s.logger.ErrorContext(ctx, "start tenant loop failed", "tenant_id", tenant.ID.String(), "error", err)
			continue
		}
		s.running[tenant.ID] = true
		loop := app.NewPollingLoop(s.loopName+"-"+tenant.ID.String(), s.interval, s.logger, fn)
		wg.Go(func() {
			if err := loop.Run(ctx); err != nil {
				s.logger.ErrorContext(ctx, "tenant loop stopped", "tenant_id", tenant.ID.String(), "error", err)
			}
		})
		s.logger.InfoContext(ctx, "tenant loop started", "tenant_id", tenant.ID.String())
	}
}
