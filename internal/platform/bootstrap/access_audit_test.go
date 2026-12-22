package bootstrap

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/kumi-blocks/libs/kumi-auth/go/accessaudit"
	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	tenantregistry "github.com/kumi-blocks/libs/kumi-tenancy/go/registry"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/kumi-blocks/libs/kumi-testkit/go/authtest"
	"github.com/kumi-blocks/libs/kumi-testkit/go/tenanttest"

	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

type accessCapture struct {
	mu     sync.Mutex
	routes []string
}

func (h *accessCapture) Enabled(context.Context, slog.Level) bool { return true }

func (h *accessCapture) Handle(_ context.Context, r slog.Record) error {
	attrs := map[string]string{}
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.String()
		return true
	})
	if attrs["kumi.audit"] != "access" {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.routes = append(h.routes, attrs["route"]+" "+attrs["http.status"])
	return nil
}

func (h *accessCapture) WithAttrs([]slog.Attr) slog.Handler { return h }

func (h *accessCapture) WithGroup(string) slog.Handler { return h }

func (h *accessCapture) drain() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	routes := h.routes
	h.routes = nil
	return routes
}

type stubReads struct{}

type holderInput struct {
	HolderID string `path:"holder_id"`
}

func (stubReads) Register(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "getHolder", Method: http.MethodGet, Path: httpkit.RoutePrefix + "/holders/{holder_id}", DefaultStatus: http.StatusOK},
		func(context.Context, *holderInput) (*struct{}, error) { return &struct{}{}, nil })
	huma.Register(api, huma.Operation{OperationID: "listLedgers", Method: http.MethodGet, Path: httpkit.RoutePrefix + "/ledgers", DefaultStatus: http.StatusOK},
		func(context.Context, *struct{}) (*struct{}, error) { return &struct{}{}, nil })
}

func newAuditedRouter(t *testing.T, mode accessaudit.Mode, tenantID ids.UUID) (http.Handler, *accessCapture) {
	t.Helper()
	tenants := tenanttest.NewFixture(tenantProduct, 0)
	tenants.AddTenant(tenancy.Tenant{ID: tenantID})
	return newFixtureRouter(t, mode, tenants)
}

func newFixtureRouter(t *testing.T, mode accessaudit.Mode, tenants *tenanttest.Fixture) (http.Handler, *accessCapture) {
	t.Helper()
	capture := &accessCapture{}
	logger := slog.New(capture)
	recorder, watcher, err := NewAccessRecorder(Config{AccessAudit: accessaudit.Config{AccessReads: mode}}, tenants.Registry, logger)
	if err != nil || watcher != nil {
		t.Fatalf("access recorder: %v, watcher %v", err, watcher)
	}
	gate, err := tenants.BuildGate()
	if err != nil {
		t.Fatal(err)
	}
	router, err := NewAPIRouter(APIRouterConfig{
		Routes: []httpkit.Registrar{stubReads{}}, Verifier: authtest.NewVerifier(), Resolver: gate, AccessRecorder: recorder,
		DocsMode: httpkit.DocsOff, Logger: logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	return router, capture
}

func sendRead(t *testing.T, router http.Handler, tenantID ids.UUID, path string, scope auth.Permission) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	authtest.SetToken(req, tenantID, string(scope))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec.Code
}

func TestTheRouterRecordsSensitiveReadsAndDenials(t *testing.T) {
	tenantID := ids.NewV7()
	router, capture := newAuditedRouter(t, accessaudit.ModeSensitive, tenantID)
	holder := httpkit.RoutePrefix + "/holders/" + ids.NewV7().String()

	if status := sendRead(t, router, tenantID, holder, httpkit.ScopeHoldersRead); status != http.StatusOK {
		t.Fatalf("holder: %d", status)
	}
	if got := capture.drain(); len(got) != 1 || got[0] != "getHolder 200" {
		t.Fatalf("holder read recorded %v, want getHolder 200", got)
	}
	if status := sendRead(t, router, tenantID, httpkit.RoutePrefix+"/ledgers", httpkit.ScopeLedgersRead); status != http.StatusOK {
		t.Fatalf("ledgers: %d", status)
	}
	if got := capture.drain(); len(got) != 0 {
		t.Fatalf("an ordinary read recorded %v", got)
	}
	if status := sendRead(t, router, tenantID, holder, httpkit.ScopeLedgersRead); status != http.StatusForbidden {
		t.Fatalf("holder without its scope: %d", status)
	}
	if got := capture.drain(); len(got) != 1 || got[0] != "getHolder 403" {
		t.Fatalf("denial recorded %v, want getHolder 403", got)
	}
}

func TestTheRouterRecordsNothingWhenTheAuditIsOff(t *testing.T) {
	tenantID := ids.NewV7()
	router, capture := newAuditedRouter(t, accessaudit.ModeOff, tenantID)
	holder := httpkit.RoutePrefix + "/holders/" + ids.NewV7().String()
	sendRead(t, router, tenantID, holder, httpkit.ScopeHoldersRead)
	sendRead(t, router, tenantID, httpkit.RoutePrefix+"/ledgers", httpkit.ScopeLedgersRead)
	if status := sendRead(t, router, tenantID, holder, httpkit.ScopeLedgersRead); status != http.StatusForbidden {
		t.Fatalf("holder without its scope: %d", status)
	}
	if got := capture.drain(); len(got) != 0 {
		t.Fatalf("recorded %v with the audit off", got)
	}
}

func TestTheRouterRecordsNothingOfATenantWithKirokuOff(t *testing.T) {
	tenants := tenanttest.NewFixture(tenantProduct, 2)
	switched, other := tenants.Tenants[0].ID, tenants.Tenants[1].ID
	setKiroku := func(window tenantregistry.Window) {
		t.Helper()
		if err := tenants.ChangeRecord(switched, func(rec *tenantregistry.Record) {
			rec.Extensions = map[string]tenantregistry.Extension{"kiroku": {Windows: []tenantregistry.Window{window}}}
		}); err != nil {
			t.Fatal(err)
		}
	}
	router, capture := newFixtureRouter(t, accessaudit.ModeAll, tenants)
	send := func(tenantID ids.UUID) []string {
		t.Helper()
		if status := sendRead(t, router, tenantID, httpkit.RoutePrefix+"/ledgers", httpkit.ScopeLedgersRead); status != http.StatusOK {
			t.Fatalf("read: %d", status)
		}
		if status := sendRead(t, router, tenantID, httpkit.RoutePrefix+"/ledgers", httpkit.ScopeHoldersRead); status != http.StatusForbidden {
			t.Fatalf("denial: %d", status)
		}
		return capture.drain()
	}
	opened, past, future := time.Now().Add(-time.Hour), time.Now().Add(-time.Minute), time.Now().Add(2*time.Minute)

	setKiroku(tenantregistry.Window{From: opened, To: &future})
	if got := send(switched); len(got) != 2 {
		t.Errorf("before the switch takes effect recorded %v, want the read and the denial", got)
	}
	setKiroku(tenantregistry.Window{From: opened, To: &past})
	if got := send(switched); len(got) != 0 {
		t.Errorf("with kiroku off recorded %v", got)
	}
	if got := send(other); len(got) != 2 {
		t.Errorf("a tenant whose record has no extensions block recorded %v, want the read and the denial", got)
	}
}

func TestKirokuModeNeedsTheBrokers(t *testing.T) {
	_, _, err := NewAccessRecorder(Config{AccessAudit: accessaudit.Config{AccessReads: accessaudit.ModeKiroku}}, tenantregistry.New(), slog.New(slog.DiscardHandler))
	if err == nil {
		t.Fatal("AUDIT_ACCESS_READS=kiroku started without KAFKA_BROKERS")
	}
}
