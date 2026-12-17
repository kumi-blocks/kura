package bootstrap

import (
	"bytes"
	"flag"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-openapi/go/apierr"
	"go.yaml.in/yaml/v3"

	"github.com/kumi-blocks/kura/internal/errcodes"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

const committedSpec = "../../../api/openapi/kura.v1.yaml"

var update = flag.Bool("update", false, "rewrite the committed OpenAPI document from the code")

func exportTestSpec(t *testing.T) []byte {
	t.Helper()
	spec, err := ExportSpec()
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

func TestCommittedSpecIsWhatTheCodeServes(t *testing.T) {
	spec := exportTestSpec(t)
	if *update {
		if err := os.WriteFile(committedSpec, spec, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	committed, err := os.ReadFile(committedSpec)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(spec, committed) {
		t.Fatalf("%s is out of date: run go test ./internal/platform/bootstrap -run TestCommittedSpec -update and commit", committedSpec)
	}
}

func TestRoutePolicyComesFromTheGeneratedSpec(t *testing.T) {
	policy, err := auth.NewRoutePolicyFromOpenAPI(exportTestSpec(t), httpkit.SecurityScheme, httpkit.DPoPScheme)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"DELETE /kura/v1/ledgers/{ledger_id}/routes/{route_code}",
		"DELETE /kura/v1/ledgers/{ledger_id}/routes/{route_code}/fees",
		"GET /kura/v1/accounts",
		"GET /kura/v1/accounts/{account_id}",
		"GET /kura/v1/accounts/{account_id}/balances",
		"GET /kura/v1/accounts/{account_id}/balances/{asset}",
		"GET /kura/v1/accounts/{account_id}/statement",
		"GET /kura/v1/assets",
		"GET /kura/v1/assets/{asset}",
		"GET /kura/v1/holders",
		"GET /kura/v1/holders/{holder_id}",
		"GET /kura/v1/holders/{holder_id}/accounts",
		"GET /kura/v1/holds",
		"GET /kura/v1/holds/{hold_id}",
		"GET /kura/v1/ledgers",
		"GET /kura/v1/ledgers/{ledger_id}",
		"GET /kura/v1/ledgers/{ledger_id}/closes",
		"GET /kura/v1/ledgers/{ledger_id}/closes/{day}",
		"GET /kura/v1/ledgers/{ledger_id}/closes/{day}/balances",
		"GET /kura/v1/ledgers/{ledger_id}/routes",
		"GET /kura/v1/ledgers/{ledger_id}/routes/{route_code}",
		"GET /kura/v1/ledgers/{ledger_id}/routes/{route_code}/fees",
		"GET /kura/v1/ledgers/{ledger_id}/routes/{route_code}/fees/versions/{fee_version}",
		"GET /kura/v1/ledgers/{ledger_id}/routes/{route_code}/versions/{route_version}",
		"GET /kura/v1/scheduled-transactions",
		"GET /kura/v1/scheduled-transactions/{scheduled_transaction_id}",
		"GET /kura/v1/transactions",
		"GET /kura/v1/transactions/{transaction_id}",
		"PATCH /kura/v1/accounts/{account_id}",
		"PATCH /kura/v1/holders/{holder_id}",
		"POST /kura/v1/accounts",
		"POST /kura/v1/assets",
		"POST /kura/v1/holders",
		"POST /kura/v1/holds",
		"POST /kura/v1/holds/{hold_id}/cancel",
		"POST /kura/v1/holds/{hold_id}/commit",
		"POST /kura/v1/ledgers",
		"POST /kura/v1/ledgers/{ledger_id}/routes",
		"POST /kura/v1/ledgers/{ledger_id}/routes/{route_code}/fees/simulation",
		"POST /kura/v1/scheduled-transactions",
		"POST /kura/v1/scheduled-transactions/{scheduled_transaction_id}/cancel",
		"POST /kura/v1/transactions",
		"POST /kura/v1/transactions/{transaction_id}/reversal",
		"PUT /kura/v1/accounts/{account_id}/balances/{asset}",
		"PUT /kura/v1/ledgers/{ledger_id}/routes/{route_code}",
		"PUT /kura/v1/ledgers/{ledger_id}/routes/{route_code}/fees",
	}
	patterns := policy.ListPatterns()
	slices.Sort(patterns)
	if !slices.Equal(patterns, want) {
		t.Errorf("patterns = %v", patterns)
	}
	permissions := policy.ListPermissions()
	slices.Sort(permissions)
	wantPermissions := []auth.Permission{
		httpkit.ScopeAccountsRead, httpkit.ScopeAccountsWrite, httpkit.ScopeAssetsRead, httpkit.ScopeAssetsWrite,
		httpkit.ScopeBalancesRead, httpkit.ScopeBalancesWrite, httpkit.ScopeFeesRead, httpkit.ScopeFeesWrite,
		httpkit.ScopeHoldersRead, httpkit.ScopeHoldersWrite, httpkit.ScopeHoldsRead, httpkit.ScopeHoldsWrite,
		httpkit.ScopeLedgersRead, httpkit.ScopeLedgersWrite, httpkit.ScopeRoutesRead, httpkit.ScopeRoutesWrite,
		httpkit.ScopeStatementsRead, httpkit.ScopeTransactionsRead, httpkit.ScopeTransactionsWrite,
	}
	if !slices.Equal(slices.Compact(permissions), wantPermissions) {
		t.Errorf("permissions = %v", permissions)
	}
}

type specOperation struct {
	OperationID string                `yaml:"operationId"`
	Surface     string                `yaml:"x-kumi-surface"`
	Codes       []string              `yaml:"x-kumi-error-codes"`
	Security    []map[string][]string `yaml:"security"`
	Responses   map[string]struct {
		Headers map[string]any `yaml:"headers"`
	} `yaml:"responses"`
}

func readOperations(t *testing.T) map[string]specOperation {
	t.Helper()
	var doc struct {
		Paths map[string]map[string]specOperation `yaml:"paths"`
	}
	if err := yaml.Unmarshal(exportTestSpec(t), &doc); err != nil {
		t.Fatal(err)
	}
	out := map[string]specOperation{}
	for path, item := range doc.Paths {
		for method, op := range item {
			out[method+" "+path] = op
		}
	}
	return out
}

func TestContractSurfacesFollowTheMethod(t *testing.T) {
	for key, op := range readOperations(t) {
		want := httpkit.SurfaceWrite
		if strings.HasPrefix(key, "get ") {
			want = httpkit.SurfaceQuery
		}
		if op.Surface != want {
			t.Errorf("%s: x-kumi-surface %q, want %q", key, op.Surface, want)
		}
	}
}

func TestOnlyTheCreationOfALedgerDependsOnTheLicense(t *testing.T) {
	for key, op := range readOperations(t) {
		declares := slices.Contains(op.Codes, "KUMI-0017")
		if declares != (key == "post /kura/v1/ledgers") {
			t.Errorf("%s: declares KUMI-0017 = %v", key, declares)
		}
	}
}

func TestOnlyTheMoneyScopesTakeTheDPoPScheme(t *testing.T) {
	money := 0
	for key, op := range readOperations(t) {
		if len(op.Security) != 1 || len(op.Security[0]) != 1 {
			t.Fatalf("%s: security %v", key, op.Security)
		}
		scopes, dpop := op.Security[0][httpkit.DPoPScheme]
		if !dpop {
			scopes = op.Security[0][httpkit.SecurityScheme]
		}
		isMoney := len(scopes) == 1 && auth.IsMoneyPermission(auth.Permission(scopes[0]))
		if dpop != isMoney {
			t.Errorf("%s: dpopAuth = %v for %v", key, dpop, scopes)
		}
		if _, challenged := op.Responses["401"].Headers["WWW-Authenticate"]; challenged != isMoney {
			t.Errorf("%s: 401 documents WWW-Authenticate = %v", key, challenged)
		}
		if isMoney {
			money++
		}
	}
	if money != 7 {
		t.Errorf("%d operations move money, want 7", money)
	}
}

func TestEveryCatalogCodeIsDeclaredByARoute(t *testing.T) {
	undocumented, err := apierr.FindUndocumented(exportTestSpec(t), append(errcodes.ListCatalog(), apierr.DefaultChain()...)...)
	if err != nil || len(undocumented) > 0 {
		t.Errorf("catalog codes no route declares: %v %v", undocumented, err)
	}
}

func TestEveryDocumentedExampleBelongsToAnOperation(t *testing.T) {
	ops := map[string]bool{}
	for _, op := range readOperations(t) {
		ops[op.OperationID] = true
	}
	for _, id := range httpkit.ListExampleOperations() {
		if !ops[id] {
			t.Errorf("examples of %s, which is not an operation", id)
		}
	}
}
