package bootstrap

import (
	"context"
	"log/slog"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-runtime/go/app"
	tenantregistry "github.com/kumi-blocks/libs/kumi-tenancy/go/registry"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

func buildTenantRecord(id ids.UUID, kind tenancy.Kind, products ...string) tenantregistry.Record {
	entitlements := map[string]tenancy.Entitlement{}
	for _, product := range products {
		entitlements[product] = tenancy.Entitlement{}
	}
	return tenantregistry.Record{
		TenantID: id, Version: 1, Status: tenancy.StatusActive, Kind: kind, Products: entitlements,
		Extensions: map[string]tenantregistry.Extension{"kiroku": {AlwaysOn: true}}, UpdatedAt: time.Now(),
	}
}

func buildSupervisors(t *testing.T, tenants tenantLister) map[string]*tenantSupervisor {
	t.Helper()
	logger := slog.New(slog.DiscardHandler)
	holds, err := NewHoldExpiryWorker(nil, tenants, HoldExpiryOptions{Scan: time.Hour, Interval: time.Hour, Batch: 1, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	scheduler, err := NewSchedulerWorker(nil, tenants, SchedulerOptions{Admission: &PostingAdmission{}, Scan: time.Hour, Interval: time.Hour, Batch: 1, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	closing, err := NewDailyCloseWorker(nil, tenants, DailyCloseOptions{Scan: time.Hour, Interval: time.Hour, Timeout: time.Second, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	supervisors := map[string]*tenantSupervisor{"relay": newRelaySupervisor(tenants, nil, nil, time.Hour, logger)}
	for name, worker := range map[string]app.Component{"holds": holds, "scheduler": scheduler, "closing": closing} {
		supervisor, ok := worker.(*tenantSupervisor)
		if !ok {
			t.Fatalf("%s runs as %T, not as the tenant supervisor", name, worker)
		}
		supervisors[name] = supervisor
	}
	return supervisors
}

func listStartedLoops(supervisor *tenantSupervisor) []ids.UUID {
	started := []ids.UUID{}
	supervisor.build = func(tenant tenancy.Tenant) (func(context.Context) error, error) {
		started = append(started, tenant.ID)
		return func(context.Context) error { return nil }, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	supervisor.startNewTenants(ctx, &wg)
	cancel()
	wg.Wait()
	return started
}

func TestOurWorkersSkipTheTenantsWithoutALedgerHere(t *testing.T) {
	saas, old := ids.NewV7(), ids.NewV7()
	tenants := tenantregistry.New()
	tenants.Apply(buildTenantRecord(saas, tenancy.KindSaaS, "kura"))
	tenants.Apply(buildTenantRecord(old, "", "kura"))
	tenants.Apply(buildTenantRecord(ids.NewV7(), tenancy.KindBYOC))
	tenants.Apply(buildTenantRecord(ids.NewV7(), tenancy.KindPlatform))
	for name, supervisor := range buildSupervisors(t, tenants) {
		if started := listStartedLoops(supervisor); !slices.Equal(started, []ids.UUID{saas, old}) {
			t.Errorf("%s started loops for %v, want only the saas tenants %v", name, started, []ids.UUID{saas, old})
		}
	}
}

func TestTheInstallationOfACustomerKeepsEveryLoop(t *testing.T) {
	customer := ids.NewV7()
	raw, err := tenantregistry.EncodeFile([]tenantregistry.Record{buildTenantRecord(customer, "", "kura")})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "tenants.json")
	writeFile(t, path, raw)
	cfg := Config{Registry: tenantregistry.Config{Feed: tenantregistry.FeedFile, File: path}}
	tenants, _, err := buildTenantRegistry(cfg, newRegistryChecker(t, path), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	for name, supervisor := range buildSupervisors(t, tenants) {
		if started := listStartedLoops(supervisor); !slices.Equal(started, []ids.UUID{customer}) {
			t.Errorf("%s started loops for %v, want the customer's own tenant", name, started)
		}
	}
}
