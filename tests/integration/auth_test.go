//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-openapi/go/apierr"
	"github.com/kumi-blocks/libs/kumi-ratelimit/go/ratelimit"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/kumi-blocks/libs/kumi-testkit/go/authtest"

	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

type activeLicense struct{}

func (activeLicense) RequireActive(context.Context) error { return nil }

// newRouter serves routes the way core-kura does, behind the route policy of the generated spec, and fails the test
// when a route answers an error code its operation does not declare.
func newRouter(t *testing.T, resolver tenancy.Resolver, routes ...httpkit.Registrar) http.Handler {
	t.Helper()
	return newLimitedRouter(t, resolver, nil, routes...)
}

func newLimitedRouter(t *testing.T, resolver tenancy.Resolver, rateLimit func(http.Handler) http.Handler, routes ...httpkit.Registrar) http.Handler {
	t.Helper()
	spec, err := bootstrap.ExportSpec()
	if err != nil {
		t.Fatal(err)
	}
	router, err := bootstrap.NewAPIRouter(bootstrap.APIRouterConfig{
		Routes: routes, Verifier: authtest.NewVerifier(), Resolver: resolver, RateLimit: rateLimit, DocsMode: httpkit.DocsOff, Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	recorder := apierr.NewRecorder()
	t.Cleanup(func() {
		undeclared, err := recorder.FindUndeclared(spec)
		if err != nil || len(undeclared) > 0 {
			t.Errorf("codes the contract does not declare: %v %v", undeclared, err)
		}
	})
	return recorder.Wrap(router)
}

func listScopes() []string {
	scopes := make([]string, 0, len(allScopes))
	for _, scope := range allScopes {
		scopes = append(scopes, string(scope))
	}
	return scopes
}

var allScopes = []auth.Permission{
	httpkit.ScopeLedgersRead, httpkit.ScopeLedgersWrite, httpkit.ScopeAssetsRead, httpkit.ScopeAssetsWrite,
	httpkit.ScopeAccountsRead, httpkit.ScopeAccountsWrite, httpkit.ScopeBalancesRead, httpkit.ScopeBalancesWrite,
	httpkit.ScopeStatementsRead, httpkit.ScopeTransactionsRead, httpkit.ScopeTransactionsWrite, httpkit.ScopeHoldsRead,
	httpkit.ScopeHoldsWrite, httpkit.ScopeHoldersRead, httpkit.ScopeHoldersWrite, httpkit.ScopeRoutesRead,
	httpkit.ScopeRoutesWrite, httpkit.ScopeFeesRead, httpkit.ScopeFeesWrite,
}

// setToken sends a DPoP-bound token with every scope: the money scopes refuse a plain bearer token (ADR 16).
func setToken(req *http.Request, tenant tenancy.Tenant) {
	authtest.SetBoundToken(req, tenant.ID, listScopes()...)
}

func TestCatalogRoutesNeedTheirScopes(t *testing.T) {
	api := newCatalogAPI(t)
	logger := slog.New(slog.DiscardHandler)
	router := newRouter(t, sharedTenants.Resolver,
		bootstrap.NewCatalogRoutes(api.db, activeLicense{}, logger),
		bootstrap.NewQueryRoutes(api.readDB, logger),
	)
	cases := []struct {
		name          string
		method, path  string
		authorization string
		status        int
		code          errs.Code
	}{
		{"read scope reads", http.MethodGet, "/kura/v1/ledgers", "Bearer " + authtest.BuildToken(api.tenant.ID, string(httpkit.ScopeLedgersRead)), http.StatusOK, ""},
		{"write needs write scope", http.MethodPost, "/kura/v1/ledgers", "Bearer " + authtest.BuildToken(api.tenant.ID, string(httpkit.ScopeLedgersRead)), http.StatusForbidden, errs.InsufficientScope.Code},
		{"scope of another resource", http.MethodGet, "/kura/v1/ledgers", "Bearer " + authtest.BuildToken(api.tenant.ID, string(httpkit.ScopeAccountsRead)), http.StatusForbidden, errs.InsufficientScope.Code},
		{"forged token", http.MethodGet, "/kura/v1/ledgers", "Bearer " + authtest.NewIssuer().SignToken(authtest.Token{TenantID: api.tenant.ID, Scopes: listScopes()}), http.StatusUnauthorized, errs.Unauthenticated.Code},
		{"unsigned token", http.MethodGet, "/kura/v1/ledgers", "Bearer e30.eyJ0aWQiOiIwMTk5MDAwMC0wMDAwLTcwMDAtODAwMC0wMDAwMDAwMDAwMGEifQ.unsigned", http.StatusUnauthorized, errs.Unauthenticated.Code},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.Header.Set("Authorization", tc.authorization)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
			}
			if tc.code != "" && !hasProblemCode(rec.Body.Bytes(), tc.code) {
				t.Fatalf("body = %s", rec.Body)
			}
		})
	}
}

func hasProblemCode(body []byte, code errs.Code) bool {
	var problem errs.Problem
	return json.Unmarshal(body, &problem) == nil && problem.Code == code
}

func TestTheRateLimitOfTheTenantAnswers429(t *testing.T) {
	api := newCatalogAPI(t)
	logger := slog.New(slog.DiscardHandler)
	limiter := ratelimit.NewMemoryLimiter(100)
	policy := ratelimit.NewStaticPolicy(ratelimit.Policy{Plan: "default", RequestsPerSecond: 1, Burst: 2})
	router := newLimitedRouter(t, sharedTenants.Resolver, ratelimit.NewMiddleware(limiter, "kura", policy, logger), bootstrap.ListQueryRoutes(api.readDB, logger)...)
	call := func(tenant tenancy.Tenant) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/kura/v1/ledgers", nil)
		setToken(req, tenant)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	for i := range 2 {
		if rec := call(api.tenant); rec.Code != http.StatusOK || rec.Header().Get("RateLimit-Policy") == "" {
			t.Fatalf("request %d inside the burst: %d %v %s", i, rec.Code, rec.Header(), rec.Body)
		}
	}
	denied := call(api.tenant)
	if denied.Code != http.StatusTooManyRequests || !hasProblemCode(denied.Body.Bytes(), errs.QuotaExceeded.Code) || denied.Header().Get("Retry-After") == "" {
		t.Fatalf("over the burst: %d %v %s", denied.Code, denied.Header(), denied.Body)
	}
	if other := call(sharedTenants.FindTenant(t, tenantSchemaB)); other.Code != http.StatusOK {
		t.Fatalf("another tenant was limited: %d %s", other.Code, other.Body)
	}
}
