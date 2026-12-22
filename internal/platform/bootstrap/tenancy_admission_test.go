package bootstrap

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-license/go/license"
	tenantregistry "github.com/kumi-blocks/libs/kumi-tenancy/go/registry"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/kumi-blocks/libs/kumi-testkit/go/authtest"

	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

const (
	activeTenant    = "01990000-0000-7000-8000-00000000000a"
	suspendedTenant = "01990000-0000-7000-8000-00000000000b"
	nagareOnly      = "01990000-0000-7000-8000-00000000000c"
	blockedTenant   = "01990000-0000-7000-8000-00000000000d"
	unknownTenant   = "01990000-0000-7000-8000-00000000000e"
)

func writeTenantsFile(t *testing.T) string {
	t.Helper()
	kura := map[string]tenancy.Entitlement{"kura": {ResourceLimits: map[string]int64{}}}
	records := []map[string]any{
		{"tenant_id": activeTenant, "version": 1, "status": "active", "products": kura},
		{"tenant_id": suspendedTenant, "version": 4, "status": "suspended", "status_reason": "payment", "products": kura},
		{"tenant_id": nagareOnly, "version": 1, "status": "active", "products": map[string]tenancy.Entitlement{"nagare": {}}},
		{"tenant_id": blockedTenant, "version": 2, "status": "active", "products": map[string]tenancy.Entitlement{"kura": {UsageBlocked: true}}},
	}
	raw, err := json.Marshal(records)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "tenants.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestTenantRegistryAdmitsOnlyActiveTenantsThatContractedKura(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	cfg := Config{Registry: tenantregistry.Config{Feed: tenantregistry.FeedFile, File: writeTenantsFile(t)}}
	reg, _, err := buildTenantRegistry(cfg, newRegistryChecker(t, cfg.Registry.File), logger)
	if err != nil {
		t.Fatal(err)
	}
	admitted, err := tenantregistry.NewGate(reg, tenantProduct)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := auth.NewRoutePolicyFromOpenAPI(exportTestSpec(t), httpkit.SecurityScheme, httpkit.DPoPScheme)
	if err != nil {
		t.Fatal(err)
	}
	authenticate := auth.NewMiddleware(authtest.NewVerifier(), policy, admitted, logger)
	var reached tenancy.Tenant
	mux := http.NewServeMux()
	mux.Handle("GET /kura/v1/ledgers", authenticate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached, _ = tenancy.FromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	})))

	cases := []struct {
		tenant string
		status int
		code   string
	}{
		{activeTenant, http.StatusOK, ""},
		{suspendedTenant, http.StatusUnauthorized, "KUMI-0013"},
		{nagareOnly, http.StatusForbidden, "KUMI-0003"},
		{blockedTenant, http.StatusForbidden, "KUMI-0016"},
		{unknownTenant, http.StatusUnauthorized, "KUMI-0013"},
	}
	for _, c := range cases {
		id, err := ids.Parse(c.tenant)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodGet, "/kura/v1/ledgers", nil)
		authtest.SetToken(req, id, "kura:ledgers:read")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		var problem struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &problem)
		if rec.Code != c.status || problem.Code != c.code {
			t.Errorf("tenant %s: %d %s, want %d %s", c.tenant, rec.Code, problem.Code, c.status, c.code)
		}
	}
	if reached.ID.String() != activeTenant || reached.Status != tenancy.StatusActive || reached.Entitlement == nil {
		t.Fatalf("admitted tenant reached the handler as %+v", reached)
	}
}

func TestTenantRegistryListsEveryTenantForTheWorkers(t *testing.T) {
	cfg := Config{Registry: tenantregistry.Config{Feed: tenantregistry.FeedFile, File: writeTenantsFile(t)}}
	reg, _, err := buildTenantRegistry(cfg, newRegistryChecker(t, cfg.Registry.File), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	listed := reg.ListTenants()
	got := make([]string, 0, len(listed))
	for _, tenant := range listed {
		got = append(got, tenant.ID.String())
	}
	if want := []string{activeTenant, suspendedTenant, nagareOnly, blockedTenant}; !slices.Equal(got, want) {
		t.Fatalf("tenants %v, want every tenant of the file in any status %v", got, want)
	}
}

func TestTenantRegistryNeedsTenancyFeed(t *testing.T) {
	if _, _, err := buildTenantRegistry(Config{}, newRegistryChecker(t, ""), slog.New(slog.DiscardHandler)); err == nil || errors.Is(err, license.ErrRegistryMode) {
		t.Fatalf("started without TENANCY_FEED, or blamed the license: %v", err)
	}
}

func TestTenantRegistryNeedsAGoodFileToStart(t *testing.T) {
	cfg := Config{Registry: tenantregistry.Config{Feed: tenantregistry.FeedFile, File: filepath.Join(t.TempDir(), "missing.json")}}
	if _, _, err := buildTenantRegistry(cfg, newRegistryChecker(t, writeTenantsFile(t)), slog.New(slog.DiscardHandler)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("want the missing file to stop the start, got %v", err)
	}
}
