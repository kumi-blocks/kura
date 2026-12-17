package httpkit

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/kumi-blocks/libs/kumi-testkit/go/authtest"
)

var tenantID = ids.NewV7()

func newTestRouter(t *testing.T) http.Handler {
	t.Helper()
	return NewRouter(slog.New(slog.DiscardHandler), newTestAuthentication(t), NotServed{})
}

func newTestAuthentication(t *testing.T) func(http.Handler) http.Handler {
	t.Helper()
	resolver, err := tenancy.NewStaticResolver(tenancy.Config{Mode: tenancy.ModeSingle, TenantID: tenantID.String(), Schema: "kura"})
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.DiscardHandler)
	authenticate, err := NewAuthentication(authtest.NewVerifier(), resolver, logger)
	if err != nil {
		t.Fatal(err)
	}
	return authenticate
}

func serve(t *testing.T, router http.Handler, method, path, authorization string) (int, errs.Problem) {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	var problem errs.Problem
	if rec.Header().Get("Content-Type") == errs.ProblemContentType {
		if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
			t.Fatal(err)
		}
	}
	return rec.Code, problem
}

func TestPingNeedsNoToken(t *testing.T) {
	if status, _ := serve(t, newTestRouter(t), http.MethodGet, "/ledger/v1/ping", ""); status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
}

func TestProtectedRoutesRejectRequestsWithoutAValidToken(t *testing.T) {
	cases := map[string]string{
		"no token":       "",
		"not a bearer":   "Basic abc",
		"not a jwt":      "Bearer abc",
		"unsigned":       "Bearer e30.eyJ0aWQiOiIwMTk5MDAwMC0wMDAwLTcwMDAtODAwMC0wMDAwMDAwMDAwMGEifQ.unsigned",
		"other issuer":   "Bearer " + authtest.NewIssuer().SignToken(authtest.Token{TenantID: tenantID}),
		"no tid":         "Bearer " + authtest.Default().SignToken(authtest.Token{}),
		"wrong audience": "Bearer " + authtest.Default().SignToken(authtest.Token{TenantID: tenantID, Audience: "other"}),
	}
	router := newTestRouter(t)
	for name, authorization := range cases {
		t.Run(name, func(t *testing.T) {
			status, problem := serve(t, router, http.MethodGet, "/ledger/v1/transactions", authorization)
			if status != http.StatusUnauthorized || problem.Code != errs.Unauthenticated.Code {
				t.Errorf("got %d %s", status, problem.Code)
			}
		})
	}
}

func TestUnknownTenantIsNotResolved(t *testing.T) {
	status, problem := serve(t, newTestRouter(t), http.MethodGet, "/ledger/v1/transactions", "Bearer "+authtest.BuildToken(ids.NewV7()))
	if status != http.StatusUnauthorized || problem.Code != errs.TenantNotResolved.Code {
		t.Fatalf("got %d %s", status, problem.Code)
	}
}

func TestKnownTenantReachesTheUnknownRoute(t *testing.T) {
	status, problem := serve(t, newTestRouter(t), http.MethodGet, "/ledger/v1/transactions", "Bearer "+authtest.BuildToken(tenantID))
	if status != http.StatusNotFound || problem.Code != errs.NotFound.Code {
		t.Fatalf("got %d %s", status, problem.Code)
	}
}

func TestUnknownRouteOutsideV1ReturnsProblemJSON(t *testing.T) {
	status, problem := serve(t, newTestRouter(t), http.MethodGet, "/nope", "")
	if status != http.StatusNotFound || problem.Code != errs.NotFound.Code || problem.Instance != "/nope" {
		t.Fatalf("got %d %+v", status, problem)
	}
}
