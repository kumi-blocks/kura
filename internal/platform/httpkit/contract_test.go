package httpkit

import (
	"log/slog"
	"net/http"
	"reflect"
	"testing"

	ledgerrest "github.com/kumi-blocks/kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-testkit/go/authtest"
)

type holderProbe struct {
	reached []string
}

func (p *holderProbe) GetHolder(w http.ResponseWriter, r *http.Request, _ ledgerrest.HolderId, _ ledgerrest.GetHolderParams) {
	p.reached = append(p.reached, r.PathValue("holder_id"))
	w.WriteHeader(http.StatusNoContent)
}

func newProbeRouter(t *testing.T) (*holderProbe, http.Handler) {
	t.Helper()
	probe := &holderProbe{}
	return probe, NewRouter(slog.New(slog.DiscardHandler), newTestAuthentication(t), struct {
		*holderProbe
		NotServed
	}{holderProbe: probe})
}

func TestEveryContractOperationIsAServerMethod(t *testing.T) {
	server := reflect.TypeFor[ledgerrest.ServerInterface]()
	if len(contractOperations) != server.NumMethod() {
		t.Fatalf("contract has %d operations, ServerInterface %d methods", len(contractOperations), server.NumMethod())
	}
	for _, op := range contractOperations {
		if _, ok := server.MethodByName(op.Method); !ok {
			t.Errorf("%s has no method %s", op.Pattern, op.Method)
		}
	}
}

func TestRouterServesOnlyTheWiredOperations(t *testing.T) {
	_, router := newProbeRouter(t)
	token := "Bearer " + authtest.BuildToken(tenantID, ListScopes()...)

	if status, _ := serve(t, router, http.MethodGet, "/ledger/v1/holders/0193a2b4-0000-7000-8000-000000000001", token); status != http.StatusNoContent {
		t.Fatalf("wired operation = %d", status)
	}
	if status, problem := serve(t, router, http.MethodGet, "/ledger/v1/holders", token); status != http.StatusNotFound || problem.Code != errs.NotFound.Code {
		t.Fatalf("unwired operation = %d %s", status, problem.Code)
	}
}

func TestParameterTheWrapperCannotBindStillReachesTheHandler(t *testing.T) {
	probe, router := newProbeRouter(t)

	status, _ := serve(t, router, http.MethodGet, "/ledger/v1/holders/not-a-uuid", "Bearer "+authtest.BuildToken(tenantID, string(ScopeHoldersRead)))
	if status != http.StatusNoContent || len(probe.reached) != 1 || probe.reached[0] != "not-a-uuid" {
		t.Fatalf("status = %d, reached = %v", status, probe.reached)
	}
}

func TestAuthenticationRunsBeforeParameterBinding(t *testing.T) {
	probe, router := newProbeRouter(t)

	if status, problem := serve(t, router, http.MethodGet, "/ledger/v1/holders/not-a-uuid", ""); status != http.StatusUnauthorized || problem.Code != errs.Unauthenticated.Code {
		t.Fatalf("got %d %s", status, problem.Code)
	}
	if len(probe.reached) != 0 {
		t.Fatalf("handler reached without a token: %v", probe.reached)
	}
}

func TestContractSurfacesFollowTheMethod(t *testing.T) {
	queries := 0
	for _, op := range contractOperations {
		if op.Surface == SurfaceQuery {
			queries++
		}
	}
	if queries == 0 || queries == len(contractOperations) {
		t.Fatalf("want both surfaces in the contract, got %d queries of %d", queries, len(contractOperations))
	}
	for name, tc := range map[string]struct {
		method    string
		extension any
		wantErr   bool
	}{
		"get as query":     {http.MethodGet, SurfaceQuery, false},
		"post as write":    {http.MethodPost, SurfaceWrite, false},
		"get as write":     {http.MethodGet, SurfaceWrite, true},
		"delete as query":  {http.MethodDelete, SurfaceQuery, true},
		"missing surface":  {http.MethodPut, nil, true},
		"surface not text": {http.MethodPatch, 1, true},
	} {
		if _, err := readSurface(tc.method, tc.extension); (err != nil) != tc.wantErr {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}
