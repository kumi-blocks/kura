package bootstrap

import (
	"bytes"
	"flag"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-openapi/go/apierr"
	"github.com/kumi-blocks/libs/kumi-testkit/go/authtest"
	"github.com/kumi-blocks/libs/kumi-testkit/go/tenanttest"
	"go.yaml.in/yaml/v3"

	"github.com/kumi-blocks/kura/internal/errcodes"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

const (
	committedSpec   = "../../../api/openapi/kura.v1.yaml"
	committedMatrix = "../../../api/openapi/kura.v1.access.csv"
)

var update = flag.Bool("update", false, "rewrite the committed OpenAPI document and the access matrix from the code")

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

func buildTestPolicy(t *testing.T) *auth.RoutePolicy {
	t.Helper()
	policy, err := auth.NewRoutePolicyFromOpenAPI(exportTestSpec(t), httpkit.SecurityScheme, httpkit.DPoPScheme)
	if err != nil {
		t.Fatal(err)
	}
	return policy
}

func TestCommittedAccessMatrixIsWhatTheContractSays(t *testing.T) {
	if err := authtest.CheckMatrixFile(committedMatrix, buildTestPolicy(t), *update); err != nil {
		t.Fatal(err)
	}
}

func TestRoutePolicyComesFromTheGeneratedSpec(t *testing.T) {
	policy := buildTestPolicy(t)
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
		"GET /kura/v1/license",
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
		httpkit.ScopeBalancesRead, httpkit.ScopeFeesRead, httpkit.ScopeFeesWrite,
		httpkit.ScopeHoldersRead, httpkit.ScopeHoldersWrite, httpkit.ScopeHoldsRead, httpkit.ScopeHoldsWrite,
		httpkit.ScopeLedgersRead, httpkit.ScopeLedgersWrite, httpkit.ScopeLicenseRead, httpkit.ScopeLimitsWrite, httpkit.ScopeRoutesRead,
		httpkit.ScopeRoutesWrite, httpkit.ScopeStatementsRead, httpkit.ScopeTransactionsRead,
		httpkit.ScopeTransactionsReverse, httpkit.ScopeTransactionsWrite,
	}
	if !slices.Equal(slices.Compact(permissions), wantPermissions) {
		t.Errorf("permissions = %v", permissions)
	}
}

type specParameter struct {
	Name string `yaml:"name"`
}

type specOperation struct {
	OperationID string                `yaml:"operationId"`
	Surface     string                `yaml:"x-kumi-surface"`
	Audit       string                `yaml:"x-kumi-audit"`
	Codes       []string              `yaml:"x-kumi-error-codes"`
	Parameters  []specParameter       `yaml:"parameters"`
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

// TestEveryRouteRefusesWhoItsScopeDoesNotTake sends each refused request of the contract to every route of both surfaces
// (ADR 42).
func TestEveryRouteRefusesWhoItsScopeDoesNotTake(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	gate, err := tenanttest.NewFixture(tenantProduct, 0).BuildGate()
	if err != nil {
		t.Fatal(err)
	}
	router, err := NewAPIRouter(APIRouterConfig{
		Routes:   append(ListWriteRoutes(nil, exportOnly{}, logger), ListQueryRoutes(nil, exportOnly{}, logger)...),
		Verifier: authtest.NewVerifier(), Resolver: gate, DocsMode: httpkit.DocsProtected, Logger: logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	undenied, err := authtest.FindUndeniedRoutes(router, buildTestPolicy(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, route := range undenied {
		t.Error(route)
	}
}

// TestOnlyKumiAuthTellsCallersApart keeps the rule of who calls in the scopes (ADR 42).
func TestOnlyKumiAuthTellsCallersApart(t *testing.T) {
	findings, err := authtest.FindCallerChecks("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, finding := range findings {
		t.Error(finding)
	}
}

func TestOnlyTheLimitAndTheFeesAskForStepUp(t *testing.T) {
	policy := buildTestPolicy(t)
	var marked []string
	for _, pattern := range policy.ListPatterns() {
		if route, _ := policy.ReadRoute(pattern); route.StepUp {
			marked = append(marked, pattern)
		}
	}
	slices.Sort(marked)
	want := []string{
		"DELETE /kura/v1/ledgers/{ledger_id}/routes/{route_code}/fees",
		"PUT /kura/v1/accounts/{account_id}/balances/{asset}",
		"PUT /kura/v1/ledgers/{ledger_id}/routes/{route_code}/fees",
	}
	if !slices.Equal(marked, want) {
		t.Errorf("step_up routes = %v, want %v", marked, want)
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
		isMoney := len(scopes) == 1 && httpkit.IsMoneyScope(auth.Permission(scopes[0]))
		if dpop != isMoney {
			t.Errorf("%s: dpopAuth = %v for %v", key, dpop, scopes)
		}
		isStepUp := len(scopes) == 1 && (scopes[0] == string(httpkit.ScopeLimitsWrite) || scopes[0] == string(httpkit.ScopeFeesWrite))
		if _, challenged := op.Responses["401"].Headers["WWW-Authenticate"]; challenged != (isMoney || isStepUp) {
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

type scopeBlock struct {
	Module string `yaml:"module"`
	Scopes []struct {
		Name        string            `yaml:"name"`
		Description string            `yaml:"description"`
		Label       map[string]string `yaml:"label"`
		Marks       []string          `yaml:"marks"`
	} `yaml:"scopes"`
}

func readScopeBlock(t *testing.T) scopeBlock {
	t.Helper()
	var doc struct {
		Scopes scopeBlock `yaml:"x-kumi-scopes"`
	}
	if err := yaml.Unmarshal(exportTestSpec(t), &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Scopes
}

func listRequiredScopes(t *testing.T) map[string]bool {
	t.Helper()
	used := map[string]bool{}
	for key, op := range readOperations(t) {
		if len(op.Security) == 0 {
			t.Errorf("%s has no security requirement", key)
		}
		for _, requirement := range op.Security {
			for _, scopes := range requirement {
				for _, scope := range scopes {
					used[scope] = true
				}
			}
		}
	}
	return used
}

func TestScopeBlockDeclaresExactlyTheScopesTheRoutesRequire(t *testing.T) {
	block := readScopeBlock(t)
	if block.Module != "kura" {
		t.Errorf("module = %q, want kura", block.Module)
	}
	used := listRequiredScopes(t)
	declared := map[string]bool{}
	for _, scope := range block.Scopes {
		if declared[scope.Name] {
			t.Errorf("%s is declared twice", scope.Name)
		}
		declared[scope.Name] = true
		if !used[scope.Name] {
			t.Errorf("%s is declared and no route requires it", scope.Name)
		}
	}
	for scope := range used {
		if !declared[scope] {
			t.Errorf("a route requires %s and x-kumi-scopes does not declare it", scope)
		}
	}
}

func TestEveryDeclaredScopeIsDescribedAndMarkedWithKnownMarks(t *testing.T) {
	block := readScopeBlock(t)
	marks := []string{httpkit.MarkMoney, httpkit.MarkStepUp, httpkit.MarkSeparated}
	for _, scope := range block.Scopes {
		if !strings.HasPrefix(scope.Name, block.Module+":") {
			t.Errorf("%s is outside the module %s", scope.Name, block.Module)
		}
		if scope.Description == "" || scope.Label["en"] == "" || scope.Label["pt"] == "" {
			t.Errorf("%s needs a description and the en and pt labels", scope.Name)
		}
		for _, mark := range scope.Marks {
			if !slices.Contains(marks, mark) {
				t.Errorf("%s has the unknown mark %q", scope.Name, mark)
			}
		}
	}
}

func TestScopeBlockMarksMoney(t *testing.T) {
	var money []string
	for _, scope := range readScopeBlock(t).Scopes {
		if slices.Contains(scope.Marks, httpkit.MarkMoney) {
			money = append(money, scope.Name)
		}
	}
	slices.Sort(money)
	if want := []string{"kura:holds:write", "kura:transactions:reverse", "kura:transactions:write"}; !slices.Equal(money, want) {
		t.Errorf("money scopes = %v, want %v", money, want)
	}
	for _, permission := range auth.MoneyPermissions {
		if strings.HasPrefix(string(permission), "kura:") && !slices.Contains(money, string(permission)) {
			t.Errorf("kumi-auth moves money with %s and x-kumi-scopes does not mark it", permission)
		}
	}
}

func TestEveryCatalogCodeIsDeclaredByARoute(t *testing.T) {
	undocumented, err := apierr.FindUndocumented(exportTestSpec(t), append(errcodes.ListCatalog(), httpkit.ListChainErrors()...)...)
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

const holderRef = "#/components/schemas/Holder"

// collectRefs adds to seen every schema node reaches, following each $ref through the components.
func collectRefs(node any, schemas map[string]any, seen map[string]bool) {
	switch v := node.(type) {
	case map[string]any:
		for key, child := range v {
			ref, isRef := child.(string)
			if key != "$ref" || !isRef {
				collectRefs(child, schemas, seen)
				continue
			}
			if seen[ref] {
				continue
			}
			seen[ref] = true
			collectRefs(schemas[strings.TrimPrefix(ref, "#/components/schemas/")], schemas, seen)
		}
	case []any:
		for _, child := range v {
			collectRefs(child, schemas, seen)
		}
	}
}

func listHolderReads(t *testing.T) []string {
	t.Helper()
	var doc struct {
		Paths      map[string]map[string]map[string]any `yaml:"paths"`
		Components struct {
			Schemas map[string]any `yaml:"schemas"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(exportTestSpec(t), &doc); err != nil {
		t.Fatal(err)
	}
	var reads []string
	for path, item := range doc.Paths {
		op, ok := item["get"]
		if !ok {
			continue
		}
		seen := map[string]bool{}
		collectRefs(op["responses"], doc.Components.Schemas, seen)
		if seen[holderRef] {
			reads = append(reads, "get "+path)
		}
	}
	return reads
}

func TestEveryReadOfHolderDataIsSensitive(t *testing.T) {
	ops := readOperations(t)
	reads := listHolderReads(t)
	if len(reads) == 0 {
		t.Fatalf("no read answers %s: the check would pass for nothing", holderRef)
	}
	for _, key := range reads {
		if ops[key].Audit != auth.AuditSensitive {
			t.Errorf("%s answers holder data without x-kumi-audit: %s", key, auth.AuditSensitive)
		}
	}
}

func TestTheSensitiveReadsAreTheHolderBalanceAndStatementReads(t *testing.T) {
	var sensitive []string
	for _, op := range readOperations(t) {
		if op.Audit != "" {
			sensitive = append(sensitive, op.OperationID)
		}
	}
	slices.Sort(sensitive)
	want := []string{"getBalance", "getHolder", "getStatement", "listBalances", "listHolderAccounts", "listHolders"}
	if !slices.Equal(sensitive, want) {
		t.Errorf("sensitive operations %v, want %v", sensitive, want)
	}
}

func TestEveryOperationDeclaresTheCodesItCanAnswer(t *testing.T) {
	for key, op := range readOperations(t) {
		if !slices.Contains(op.Codes, string(errs.UsageLimitReached.Code)) {
			t.Errorf("%s does not declare %s", key, errs.UsageLimitReached.Code)
		}
		if isWrite := !strings.HasPrefix(key, "get "); isWrite != slices.Contains(op.Codes, string(errs.Conflict.Code)) {
			t.Errorf("%s: declares %s = %v", key, errs.Conflict.Code, !isWrite)
		}
		takesKey := slices.ContainsFunc(op.Parameters, func(p specParameter) bool { return p.Name == "Idempotency-Key" })
		isSimulation := op.OperationID == "simulateFees"
		if isWrite := !strings.HasPrefix(key, "get "); takesKey != (isWrite && !isSimulation) {
			t.Errorf("%s: takes Idempotency-Key = %v", key, takesKey)
		}
		for _, code := range []errs.Code{errs.IdempotencyKeyReused.Code, errs.IdempotencyInProgress.Code} {
			if slices.Contains(op.Codes, string(code)) != takesKey {
				t.Errorf("%s: takes the key = %v, declares %s = %v", key, takesKey, code, !takesKey)
			}
		}
		for status, response := range op.Responses {
			if _, documented := response.Headers["Idempotent-Replayed"]; takesKey && strings.HasPrefix(status, "2") && !documented {
				t.Errorf("%s: %s does not document Idempotent-Replayed", key, status)
			}
		}
	}
}
