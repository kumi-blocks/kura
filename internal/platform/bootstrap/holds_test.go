package bootstrap

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

func TestValidateHoldExpiryConfig(t *testing.T) {
	for name, cfg := range map[string]Config{
		"no interval": {HoldExpiryBatch: 10},
		"no batch":    {HoldExpiryInterval: time.Second},
	} {
		if err := validateHoldExpiryConfig(cfg); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if err := validateHoldExpiryConfig(Config{HoldExpiryInterval: time.Second, HoldExpiryBatch: 10}); err != nil {
		t.Errorf("want valid config accepted, got %v", err)
	}
}

func TestHoldsWorkerUsesTheJobsDatabaseOnly(t *testing.T) {
	sel := selection{worker: true, workers: Workers{Holds: true}}
	if !sel.usesJobsDB() || sel.usesWriteDB() || sel.usesReadDB() {
		t.Fatalf("holds worker: jobs %v write %v read %v, want jobs only", sel.usesJobsDB(), sel.usesWriteDB(), sel.usesReadDB())
	}
}

type changingTenants struct {
	mu    sync.Mutex
	lists [][]tenancy.Tenant
	calls int
}

func (c *changingTenants) ListTenants(context.Context) ([]tenancy.Tenant, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	if c.calls == 2 {
		return nil, errors.New("database down")
	}
	return c.lists[min(c.calls-1, len(c.lists)-1)], nil
}

func TestTenantSupervisorStartsOneLoopPerTenantIncludingLateOnes(t *testing.T) {
	first := tenancy.Tenant{ID: ids.NewV7(), Resources: tenancy.Resources{Schema: "first"}}
	late := tenancy.Tenant{ID: ids.NewV7(), Resources: tenancy.Resources{Schema: "late"}}
	broken := tenancy.Tenant{ID: ids.NewV7(), Resources: tenancy.Resources{Schema: "broken"}}
	tenants := &changingTenants{lists: [][]tenancy.Tenant{{first}, nil, {first, late, broken}}}

	var built sync.Map
	var ticks atomic.Int64
	build := func(tenant tenancy.Tenant) (func(context.Context) error, error) {
		if tenant.ID == broken.ID {
			return nil, errors.New("cannot build")
		}
		if _, loaded := built.LoadOrStore(tenant.ID, true); loaded {
			t.Errorf("loop for %s built twice", tenant.Resources.Schema)
		}
		return func(context.Context) error { ticks.Add(1); return nil }, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	supervisor := newTenantSupervisor("test", "test-loop", tenants, time.Millisecond, time.Millisecond, build, slog.New(slog.DiscardHandler))
	done := make(chan error, 1)
	go func() { done <- supervisor.Run(ctx) }()

	deadline := time.Now().Add(5 * time.Second)
	for {
		_, lateBuilt := built.Load(late.ID)
		if lateBuilt && ticks.Load() > 4 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("late tenant loop never started")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if supervisor.running[broken.ID] {
		t.Fatal("a tenant whose loop failed to build is marked running")
	}
}

func TestHoldExpiryWorkerIsNamedAfterItsLoops(t *testing.T) {
	worker, err := NewHoldExpiryWorker(nil, &changingTenants{}, HoldExpiryOptions{
		Scan: time.Second, Interval: time.Second, Batch: 10, Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := worker.Name(); got != "hold-expiries" {
		t.Fatalf("worker name %q, want hold-expiries", got)
	}
}
