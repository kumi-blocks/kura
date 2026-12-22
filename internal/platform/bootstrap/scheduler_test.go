package bootstrap

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	tenantregistry "github.com/kumi-blocks/libs/kumi-tenancy/go/registry"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/kumi-blocks/libs/kumi-testkit/go/tenanttest"
)

func TestValidateSchedulerConfig(t *testing.T) {
	for name, cfg := range map[string]Config{
		"no interval": {SchedulerBatch: 10},
		"no batch":    {SchedulerInterval: time.Second},
	} {
		if err := validateSchedulerConfig(cfg); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if err := validateSchedulerConfig(Config{SchedulerInterval: time.Second, SchedulerBatch: 10}); err != nil {
		t.Errorf("want valid config accepted, got %v", err)
	}
}

func TestSchedulerWorkerNeedsAnAdmission(t *testing.T) {
	_, err := NewSchedulerWorker(nil, &changingTenants{}, SchedulerOptions{Scan: time.Second, Interval: time.Second, Batch: 1, Logger: slog.New(slog.DiscardHandler)})
	if err == nil {
		t.Fatal("a scheduler without an admission would post for a suspended tenant")
	}
}

func isReady(context.Context) error { return nil }

func newPostingAdmission(t *testing.T, tenants *tenantregistry.Registry, ready func(context.Context) error) *PostingAdmission {
	t.Helper()
	admission, err := NewPostingAdmission(tenants, ready)
	if err != nil {
		t.Fatal(err)
	}
	return admission
}

func TestPostingAdmissionFollowsTheGateOfTheRequests(t *testing.T) {
	setStatus := func(status tenancy.Status) func(*tenantregistry.Record) {
		return func(rec *tenantregistry.Record) { rec.Status = status }
	}
	cases := []struct {
		name   string
		change func(*tenantregistry.Record)
		want   *errs.Definition
	}{
		{"active", setStatus(tenancy.StatusActive), nil},
		{"provisioning", setStatus(tenancy.StatusProvisioning), &errs.TenantNotResolved},
		{"suspended", setStatus(tenancy.StatusSuspended), &errs.TenantNotResolved},
		{"closed", setStatus(tenancy.StatusClosed), &errs.TenantNotResolved},
		{"not contracted", func(rec *tenantregistry.Record) { delete(rec.Products, tenantProduct) }, &errs.ModuleNotContracted},
		{"usage blocked", func(rec *tenantregistry.Record) {
			rec.Products[tenantProduct] = tenancy.Entitlement{UsageBlocked: true}
		}, &errs.UsageLimitReached},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixture := tenanttest.NewFixture(tenantProduct, 1)
			tenant := fixture.Tenants[0]
			if err := fixture.ChangeRecord(tenant.ID, tc.change); err != nil {
				t.Fatal(err)
			}
			err := newPostingAdmission(t, fixture.Registry, isReady).AdmitPosting(tenanttest.NewContext(tenant))
			if tc.want == nil {
				if err != nil {
					t.Fatalf("refused an active tenant: %v", err)
				}
				return
			}
			if !errs.HasCode(err, *tc.want) {
				t.Fatalf("err = %v, want %s", err, tc.want.Code)
			}
		})
	}
}

func TestPostingAdmissionDoesNotRefuseWhatItCannotTell(t *testing.T) {
	fixture := tenanttest.NewFixture(tenantProduct, 1)
	tenant := fixture.Tenants[0]
	if err := fixture.ChangeRecord(tenant.ID, func(rec *tenantregistry.Record) { rec.Status = tenancy.StatusSuspended }); err != nil {
		t.Fatal(err)
	}
	notLoaded := newPostingAdmission(t, fixture.Registry, func(context.Context) error { return tenantregistry.ErrNotLoaded })
	loaded := newPostingAdmission(t, fixture.Registry, isReady)
	for name, err := range map[string]error{
		"registry not loaded": notLoaded.AdmitPosting(tenanttest.NewContext(tenant)),
		"tenant not in it":    loaded.AdmitPosting(tenanttest.NewContext(tenancy.Tenant{ID: ids.NewV7()})),
		"no tenant":           loaded.AdmitPosting(context.Background()),
	} {
		if err == nil {
			t.Errorf("%s: admitted", name)
			continue
		}
		if refusal, refused := errs.As(err); refused {
			t.Errorf("%s: refused for good with %s", name, refusal.Code())
		}
	}
	if err := notLoaded.AdmitPosting(tenanttest.NewContext(tenant)); !errors.Is(err, tenantregistry.ErrNotLoaded) {
		t.Errorf("err = %v, want the feed error", err)
	}
}

// A file feed that stopped reading long ago keeps the last known state, as the requests do (ADR 09 section 4.5).
func TestPostingAdmissionKeepsTheLastKnownStateOfAStaleRegistry(t *testing.T) {
	fixture := tenanttest.NewFixture(tenantProduct, 2)
	active, suspended := fixture.Tenants[0], fixture.Tenants[1]
	err := fixture.ChangeRecord(active.ID, func(rec *tenantregistry.Record) {
		rec.Extensions = map[string]tenantregistry.Extension{"nagare": {}}
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = fixture.ChangeRecord(suspended.ID, func(rec *tenantregistry.Record) { rec.Status = tenancy.StatusSuspended }); err != nil {
		t.Fatal(err)
	}
	path := t.TempDir() + "/tenants.json"
	if err = fixture.WriteFile(path); err != nil {
		t.Fatal(err)
	}
	stale := tenantregistry.New()
	feed, err := tenantregistry.NewFileFeed(tenantregistry.FileConfig{Path: path, ReloadEvery: time.Nanosecond, StaleAfter: time.Nanosecond}, stale)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Millisecond)
	if !stale.Admits(active.ID, "nagare", time.Now()) {
		t.Fatal("the registry is not stale: it still refuses by an extension that is off")
	}

	admission := newPostingAdmission(t, stale, feed.Ready)
	if err := admission.AdmitPosting(tenanttest.NewContext(active)); err != nil {
		t.Errorf("active tenant refused: %v", err)
	}
	if err := admission.AdmitPosting(tenanttest.NewContext(suspended)); !errs.HasCode(err, errs.TenantNotResolved) {
		t.Errorf("suspended tenant: %v, want KUMI-0013", err)
	}
}
