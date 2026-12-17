//go:build integration

package integration

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/kumi-blocks/libs/kumi-testkit/go/authtest"

	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

func newAuthentication(t *testing.T, resolver tenancy.Resolver, logger *slog.Logger) func(http.Handler) http.Handler {
	t.Helper()
	authenticate, err := httpkit.NewAuthentication(authtest.NewVerifier(), resolver, logger)
	if err != nil {
		t.Fatal(err)
	}
	return authenticate
}

func setToken(req *http.Request, tenant tenancy.Tenant) {
	authtest.SetToken(req, tenant.ID, httpkit.ListScopes()...)
}

func TestCatalogRoutesNeedTheirScopes(t *testing.T) {
	api := newCatalogAPI(t)
	logger := slog.New(slog.DiscardHandler)
	router := httpkit.NewRouter(logger, newAuthentication(t, sharedTenants.Resolver, logger), &bootstrap.APIServer{
		CatalogRoutes: bootstrap.NewCatalogRoutes(api.db, logger),
		QueryRoutes:   bootstrap.NewQueryRoutes(api.readDB, logger),
	})
	cases := []struct {
		name          string
		method, path  string
		authorization string
		status        int
		code          errs.Code
	}{
		{"read scope reads", http.MethodGet, "/ledger/v1/ledgers", "Bearer " + authtest.BuildToken(api.tenant.ID, string(httpkit.ScopeLedgersRead)), http.StatusOK, ""},
		{"write needs write scope", http.MethodPost, "/ledger/v1/ledgers", "Bearer " + authtest.BuildToken(api.tenant.ID, string(httpkit.ScopeLedgersRead)), http.StatusForbidden, errs.InsufficientScope.Code},
		{"scope of another resource", http.MethodGet, "/ledger/v1/ledgers", "Bearer " + authtest.BuildToken(api.tenant.ID, string(httpkit.ScopeAccountsRead)), http.StatusForbidden, errs.InsufficientScope.Code},
		{"forged token", http.MethodGet, "/ledger/v1/ledgers", "Bearer " + authtest.NewIssuer().SignToken(authtest.Token{TenantID: api.tenant.ID, Scopes: httpkit.ListScopes()}), http.StatusUnauthorized, errs.Unauthenticated.Code},
		{"unsigned token", http.MethodGet, "/ledger/v1/ledgers", "Bearer e30.eyJ0aWQiOiIwMTk5MDAwMC0wMDAwLTcwMDAtODAwMC0wMDAwMDAwMDAwMGEifQ.unsigned", http.StatusUnauthorized, errs.Unauthenticated.Code},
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
