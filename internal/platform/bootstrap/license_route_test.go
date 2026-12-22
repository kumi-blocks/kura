package bootstrap

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-license/go/license"
	"github.com/kumi-blocks/libs/kumi-license/go/license/licensetest"
	"github.com/kumi-blocks/libs/kumi-testkit/go"
	"github.com/kumi-blocks/libs/kumi-testkit/go/authtest"
	"github.com/kumi-blocks/libs/kumi-testkit/go/tenanttest"

	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

func newLicenseRouter(t *testing.T, checker *license.Checker) (http.Handler, ids.UUID) {
	t.Helper()
	tenants := tenanttest.NewFixture(tenantProduct, 1)
	gate, err := tenants.BuildGate()
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.DiscardHandler)
	router, err := NewAPIRouter(APIRouterConfig{
		Routes: ListQueryRoutes(nil, checker, logger), Verifier: authtest.NewVerifier(), Resolver: gate,
		DocsMode: httpkit.DocsOff, Logger: logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	return router, tenants.Tenants[0].ID
}

func getLicense(t *testing.T, router http.Handler, tenantID ids.UUID, scope string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, httpkit.RoutePrefix+"/license", nil)
	authtest.SetToken(req, tenantID, scope)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec.Code, decodeBody(t, rec.Body.Bytes())
}

func decodeBody(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	return body
}

func TestGetLicenseShowsTheInstalledLicenseAndNothingElse(t *testing.T) {
	tenantsFile := writeTenantsFile(t)
	checker := newRegistryChecker(t, tenantsFile)
	router, tenantID := newLicenseRouter(t, checker)

	status, body := getLicense(t, router, tenantID, string(httpkit.ScopeLicenseRead))
	if status != http.StatusOK || body["license_id"] != "lic-test" || body["state"] != "expiring" || body["registry_matches"] != false {
		t.Fatalf("before the tenants file is verified: %d %v", status, body)
	}
	want := []string{"days_remaining", "expires_at", "license_id", "not_before", "products", "registry_matches", "state"}
	if keys := slices.Sorted(maps.Keys(body)); !slices.Equal(keys, want) {
		t.Errorf("fields = %v, want %v", keys, want)
	}
	if status, body = getLicense(t, router, tenantID, string(httpkit.ScopeLedgersRead)); status != http.StatusForbidden || body["code"] != "KUMI-0004" {
		t.Errorf("without the scope: %d %v", status, body)
	}
}

func TestGetLicenseIsNotFoundWhereTheLicenseIsOurs(t *testing.T) {
	router, tenantID := newLicenseRouter(t, newRegistryChecker(t, ""))
	if status, body := getLicense(t, router, tenantID, string(httpkit.ScopeLicenseRead)); status != http.StatusNotFound || body["code"] != "KUMI-0005" {
		t.Fatalf("saas license: %d %v", status, body)
	}
}

func TestTheQueryProcessServesItsLicense(t *testing.T) {
	tenants := tenanttest.NewFixture(tenantProduct, 1)
	tenantsFile := filepath.Join(t.TempDir(), "tenants.json")
	if err := tenants.WriteFile(tenantsFile); err != nil {
		t.Fatal(err)
	}
	issuer := licensetest.NewIssuer(t)
	licenseFile := filepath.Join(t.TempDir(), "license.jwt")
	replaceLicense(t, issuer, licenseFile, buildPairedLicense(t, tenantsFile))
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"RUN_MODE": "api", "KURA_API_SURFACES": "query", "DATABASE_URL": "postgres://kura_app@localhost:1/kura", "KAFKA_BROKERS": "localhost:1",
		"TENANCY_FEED": "file", "TENANCY_FEED_FILE": tenantsFile, "LICENSE_FILE": licenseFile,
		"HTTP_ADDR": addr, "ADMIN_ADDR": "127.0.0.1:0", "OTEL_SDK_DISABLED": "true", "SHUTDOWN_DRAIN_DELAY": "0s",
	} {
		t.Setenv(key, value)
	}
	authtest.SetAuthEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan error, 1)
	go func() { stopped <- Run(ctx, "test", WithLicenseVerifier(issuer.BuildVerifier(t))) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-stopped:
			if err != nil {
				t.Errorf("the query process stopped with error: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("the query process did not stop")
		}
	})

	var body map[string]any
	testkit.WaitFor(t, "the query process", func() bool {
		req, err := http.NewRequest(http.MethodGet, "http://"+addr+httpkit.RoutePrefix+"/license", nil)
		if err != nil {
			t.Fatal(err)
		}
		authtest.SetToken(req, tenants.Tenants[0].ID, string(httpkit.ScopeLicenseRead))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return false
		}
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode == http.StatusOK && json.NewDecoder(resp.Body).Decode(&body) == nil
	})
	if body["registry_matches"] != true {
		t.Fatalf("license = %v, want the pair to match", body)
	}
}
