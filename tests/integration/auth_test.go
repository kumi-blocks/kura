//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-openapi/go/apierr"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/kumi-blocks/libs/kumi-testkit/go/authtest"

	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

type activeLicense struct{}

func (activeLicense) RequireActive(context.Context) error { return nil }

// newRouter serves routes the way core-kura does, behind the route policy of the generated spec, and fails the test
// when a route answers an error code its operation does not declare. The router is built on the first request: it reads
// the whole spec, which is slow under the race detector, and many tests never call one of theirs.
func newRouter(t *testing.T, resolver tenancy.Resolver, routes ...httpkit.Registrar) http.Handler {
	t.Helper()
	build := sync.OnceValues(func() (http.Handler, error) {
		spec, err := bootstrap.ExportSpec()
		if err != nil {
			return nil, err
		}
		router, err := bootstrap.NewAPIRouter(bootstrap.APIRouterConfig{
			Routes: routes, Verifier: authtest.NewVerifier(), Resolver: resolver, DocsMode: httpkit.DocsOff, Logger: slog.New(slog.DiscardHandler),
		})
		if err != nil {
			return nil, err
		}
		recorder := apierr.NewRecorder()
		t.Cleanup(func() {
			undeclared, err := recorder.FindUndeclared(spec)
			if err != nil || len(undeclared) > 0 {
				t.Errorf("codes the contract does not declare: %v %v", undeclared, err)
			}
		})
		return recorder.Wrap(router), nil
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		router, err := build()
		if err != nil {
			t.Errorf("build the router: %v", err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		router.ServeHTTP(w, r)
	})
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
	httpkit.ScopeAccountsRead, httpkit.ScopeAccountsWrite, httpkit.ScopeBalancesRead, httpkit.ScopeLimitsWrite,
	httpkit.ScopeStatementsRead, httpkit.ScopeTransactionsRead, httpkit.ScopeTransactionsWrite,
	httpkit.ScopeTransactionsReverse, httpkit.ScopeHoldsRead,
	httpkit.ScopeHoldsWrite, httpkit.ScopeHoldersRead, httpkit.ScopeHoldersWrite, httpkit.ScopeRoutesRead,
	httpkit.ScopeRoutesWrite, httpkit.ScopeFeesRead, httpkit.ScopeFeesWrite, httpkit.ScopeLicenseRead,
}

// setToken sends a DPoP-bound token with every scope: the money scopes refuse a plain bearer token (ADR 16).
func setToken(req *http.Request, tenant tenancy.Tenant) {
	authtest.SetBoundToken(req, tenant.ID, listScopes()...)
}

func TestCatalogRoutesNeedTheirScopes(t *testing.T) {
	api := newCatalogAPI(t)
	logger := slog.New(slog.DiscardHandler)
	router := newRouter(t, sharedGate,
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

func TestMoneyRoutesTakeOnlyAProvenTokenWithMFA(t *testing.T) {
	api := newCatalogAPI(t)
	logger := slog.New(slog.DiscardHandler)
	const publicOrigin = "https://api.kumi.example"
	proofs, err := auth.NewProofVerifier(auth.ProofConfig{Origins: []string{publicOrigin}})
	if err != nil {
		t.Fatal(err)
	}
	router, err := bootstrap.NewAPIRouter(bootstrap.APIRouterConfig{
		Routes: bootstrap.ListWriteRoutes(api.db, activeLicense{}, logger), Verifier: authtest.NewVerifier(auth.WithProofs(proofs)),
		Resolver: sharedGate, DocsMode: httpkit.DocsOff, Logger: logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	key := authtest.DefaultProofKey()
	bound := func(methods ...string) string {
		return authtest.Default().SignToken(authtest.Token{
			TenantID: api.tenant.ID, Scopes: listScopes(), ProofKeyThumbprint: key.ToThumbprint(), AuthMethods: methods,
		})
	}
	signFor := func(origin, raw string) string {
		return key.SignProof(httptest.NewRequest(http.MethodPost, origin+"/kura/v1/transactions", nil), raw)
	}
	cases := []struct {
		name, authorization, proof, challenge string
		status                                int
	}{
		{"bearer token", "Bearer " + authtest.BuildToken(api.tenant.ID, listScopes()...), "", `DPoP error="invalid_token"`, http.StatusUnauthorized},
		{"bound token without a proof", "DPoP " + bound(), "", `DPoP error="invalid_dpop_proof"`, http.StatusUnauthorized},
		{"proof for another origin", "DPoP " + bound(), "", `DPoP error="invalid_dpop_proof"`, http.StatusUnauthorized},
		{"person without mfa", "DPoP " + bound("pwd"), "public", `DPoP error="insufficient_user_authentication"`, http.StatusUnauthorized},
		{"person with mfa", "DPoP " + bound("pwd", "mfa"), "public", "", http.StatusBadRequest},
		{"app", "DPoP " + bound(), "public", "", http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/kura/v1/transactions", strings.NewReader(`{}`))
			req.Host = "core-kura:8080"
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Idempotency-Key", ids.NewV7().String())
			req.Header.Set("Authorization", tc.authorization)
			raw := strings.TrimPrefix(strings.TrimPrefix(tc.authorization, "DPoP "), "Bearer ")
			switch {
			case tc.proof == "public":
				req.Header.Set("DPoP", signFor(publicOrigin, raw))
			case tc.name == "proof for another origin":
				req.Header.Set("DPoP", signFor("https://evil.example", raw))
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.status, rec.Body)
			}
			if tc.status == http.StatusUnauthorized {
				if !hasProblemCode(rec.Body.Bytes(), errs.Unauthenticated.Code) || !strings.HasPrefix(rec.Header().Get("WWW-Authenticate"), tc.challenge) {
					t.Fatalf("refusal: %v %s", rec.Header(), rec.Body)
				}
			}
		})
	}
}

func TestReversalAndOverdraftLimitTakeTheirOwnScopes(t *testing.T) {
	api := newCatalogAPI(t)
	router := newRouter(t, sharedGate, bootstrap.ListWriteRoutes(api.db, activeLicense{}, slog.New(slog.DiscardHandler))...)
	reversal := "/kura/v1/transactions/" + ids.NewV7().String() + "/reversal"
	limit := "/kura/v1/accounts/" + ids.NewV7().String() + "/balances/BRL"
	cases := []struct {
		name         string
		method, path string
		scope        auth.Permission
		bound        bool
		status       int
		code         errs.Code
	}{
		{"posting does not reverse", http.MethodPost, reversal, httpkit.ScopeTransactionsWrite, true, http.StatusForbidden, errs.InsufficientScope.Code},
		{"reverse reaches the handler", http.MethodPost, reversal, httpkit.ScopeTransactionsReverse, true, http.StatusNotFound, errs.NotFound.Code},
		{"reverse moves money", http.MethodPost, reversal, httpkit.ScopeTransactionsReverse, false, http.StatusUnauthorized, errs.Unauthenticated.Code},
		{"reading balances does not set the limit", http.MethodPut, limit, httpkit.ScopeBalancesRead, false, http.StatusForbidden, errs.InsufficientScope.Code},
		{"limits reach the handler", http.MethodPut, limit, httpkit.ScopeLimitsWrite, false, http.StatusNotFound, errs.NotFound.Code},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Idempotency-Key", ids.NewV7().String())
			if tc.bound {
				authtest.SetBoundToken(req, api.tenant.ID, string(tc.scope))
			} else {
				req.Header.Set("Authorization", "Bearer "+authtest.BuildToken(api.tenant.ID, string(tc.scope)))
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != tc.status || !hasProblemCode(rec.Body.Bytes(), tc.code) {
				t.Fatalf("status = %d, want %d %s: %s", rec.Code, tc.status, tc.code, rec.Body)
			}
		})
	}
}
