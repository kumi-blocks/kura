package httpkit

import (
	"log/slog"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/kumi-blocks/libs/kumi-testkit/go/authtest"
)

func newStubRouter(t *testing.T, patterns ...string) http.Handler {
	t.Helper()
	authenticate := newTestAuthentication(t)
	mux := http.NewServeMux()
	for _, pattern := range patterns {
		mux.Handle(pattern, authenticate(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		})))
	}
	return mux
}

func TestScopesAreEnforcedPerRoute(t *testing.T) {
	router := newStubRouter(t, "POST /ledger/v1/transactions", "GET /ledger/v1/transactions/{transaction_id}", "DELETE /ledger/v1/transactions/{transaction_id}")
	cases := []struct {
		name, method, path string
		scopes             []string
		status             int
		code               errs.Code
	}{
		{"write with write scope", http.MethodPost, "/ledger/v1/transactions", []string{string(ScopeTransactionsWrite)}, http.StatusNoContent, ""},
		{"write with read scope", http.MethodPost, "/ledger/v1/transactions", []string{string(ScopeTransactionsRead)}, http.StatusForbidden, errs.InsufficientScope.Code},
		{"write without scopes", http.MethodPost, "/ledger/v1/transactions", nil, http.StatusForbidden, errs.InsufficientScope.Code},
		{"read with read scope", http.MethodGet, "/ledger/v1/transactions/1", []string{string(ScopeTransactionsRead)}, http.StatusNoContent, ""},
		{"read with write scope", http.MethodGet, "/ledger/v1/transactions/1", []string{string(ScopeTransactionsWrite)}, http.StatusForbidden, errs.InsufficientScope.Code},
		{"route without a permission", http.MethodDelete, "/ledger/v1/transactions/1", ListScopes(), http.StatusForbidden, errs.InsufficientScope.Code},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, problem := serve(t, router, tc.method, tc.path, "Bearer "+authtest.BuildToken(tenantID, tc.scopes...))
			if status != tc.status || problem.Code != tc.code {
				t.Fatalf("got %d %s", status, problem.Code)
			}
		})
	}
}

func TestEveryPermissionIsValid(t *testing.T) {
	if _, err := NewRoutePolicy(); err != nil {
		t.Fatal(err)
	}
	if len(ListScopes()) != 19 {
		t.Fatalf("scopes = %v", ListScopes())
	}
}

func TestEveryContractOperationHasAPermission(t *testing.T) {
	raw, err := os.ReadFile("../../../api/openapi/kura-ledger.v1.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var contract struct {
		Paths map[string]map[string]any `yaml:"paths"`
	}
	if err := yaml.Unmarshal(raw, &contract); err != nil {
		t.Fatal(err)
	}
	var operations []string
	for path, item := range contract.Paths {
		for method := range item {
			switch method {
			case "get", "post", "put", "patch", "delete":
				operations = append(operations, strings.ToUpper(method)+" "+path)
			}
		}
	}
	slices.Sort(operations)
	patterns := slices.Sorted(maps.Keys(RoutePermissions))
	if !slices.Equal(operations, patterns) {
		t.Fatalf("contract operations and RoutePermissions differ\ncontract: %v\npolicy:   %v", operations, patterns)
	}
}

func TestAdmissionRunsInOrderAfterTokenScopeAndTenant(t *testing.T) {
	resolver, err := tenancy.NewStaticResolver(tenancy.Config{Mode: tenancy.ModeSingle, TenantID: tenantID.String(), Schema: "kura"})
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	admit := func(name string) func(http.Handler) http.Handler {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				tenant, err := tenancy.Require(r.Context())
				if err != nil || tenant.ID != tenantID {
					t.Errorf("%s ran without the verified tenant: %v", name, err)
				}
				calls = append(calls, name)
				next.ServeHTTP(w, r)
			})
		}
	}
	authenticate, err := NewAuthentication(authtest.NewVerifier(), resolver, slog.New(slog.DiscardHandler), admit("rate limit"), admit("quota"))
	if err != nil {
		t.Fatal(err)
	}
	router := http.NewServeMux()
	router.Handle("GET /ledger/v1/ledgers", authenticate(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })))

	if status, _ := serve(t, router, http.MethodGet, "/ledger/v1/ledgers", ""); status != http.StatusUnauthorized || len(calls) != 0 {
		t.Fatalf("without token: status %d, admission %v", status, calls)
	}
	if status, _ := serve(t, router, http.MethodGet, "/ledger/v1/ledgers", "Bearer "+authtest.BuildToken(tenantID, string(ScopeAccountsRead))); status != http.StatusForbidden || len(calls) != 0 {
		t.Fatalf("without scope: status %d, admission %v", status, calls)
	}
	status, _ := serve(t, router, http.MethodGet, "/ledger/v1/ledgers", "Bearer "+authtest.BuildToken(tenantID, string(ScopeLedgersRead)))
	if status != http.StatusOK || !slices.Equal(calls, []string{"rate limit", "quota"}) {
		t.Errorf("status %d, admission ran %v", status, calls)
	}
}
