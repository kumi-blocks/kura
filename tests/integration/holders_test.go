//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	ledgerrest "github.com/kumi-blocks/kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-testkit/go/authtest"

	"github.com/kumi-blocks/kura/internal/holders/holdersapi"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

const codeForeignKeyViolation = "23503"

func newTenantAPI(t *testing.T, schema string) *catalogAPI {
	t.Helper()
	api := newCatalogAPI(t)
	api.tenant = sharedTenants.FindTenant(t, schema)
	return api
}

func generateCPF() string {
	digits := make([]int, 9, 11)
	for i := range digits {
		digits[i] = rand.IntN(10)
	}
	for _, size := range []int{9, 10} {
		sum := 0
		for i := 0; i < size; i++ {
			sum += digits[i] * (size + 1 - i)
		}
		digits = append(digits, sum*10%11%10)
	}
	var b strings.Builder
	for _, digit := range digits {
		b.WriteByte(byte('0' + digit))
	}
	return b.String()
}

func formatCPF(cpf string) string {
	return cpf[:3] + "." + cpf[3:6] + "." + cpf[6:9] + "-" + cpf[9:]
}

func (a *catalogAPI) createHolder(document string, holderType ledgerrest.HolderType, name string) ledgerrest.Holder {
	a.t.Helper()
	var holder ledgerrest.Holder
	a.expect(a.send(http.MethodPost, "/ledger/v1/holders", ledgerrest.CreateHolderRequest{Document: document, Type: holderType, Name: name}), http.StatusCreated, &holder)
	return holder
}

func (a *catalogAPI) assertNoDocument(response catalogResponse, document string) {
	a.t.Helper()
	if strings.Contains(string(response.body), document) {
		a.t.Fatalf("the response repeats the document: %s", response.body)
	}
}

func TestHoldersAreRegisteredReadUpdatedAndPaged(t *testing.T) {
	api := newCatalogAPI(t)
	cpf := generateCPF()
	person := api.createHolder(formatCPF(cpf), ledgerrest.Individual, "Maria")
	company := api.createHolder("12.abc.345/01de-35", ledgerrest.Company, "Acme")
	if person.Document != cpf || person.Status != ledgerrest.HolderStatusActive || person.Version != 1 {
		t.Fatalf("person = %+v", person)
	}
	if company.Document != "12ABC34501DE35" {
		t.Fatalf("company document = %q", company.Document)
	}
	api.assertHolderReads(person, cpf)
	api.assertHolderPages(person, company)
	api.assertHolderUpdates(person, cpf)
}

func (a *catalogAPI) assertHolderReads(person ledgerrest.Holder, cpf string) {
	a.t.Helper()
	var fetched ledgerrest.Holder
	a.expect(a.send(http.MethodGet, "/ledger/v1/holders/"+person.Id.String(), nil), http.StatusOK, &fetched)
	if fetched.Id != person.Id || fetched.Document != cpf || fetched.Type != ledgerrest.Individual {
		a.t.Fatalf("fetched = %+v", fetched)
	}
	a.expectProblem(a.send(http.MethodGet, "/ledger/v1/holders/"+ids.NewV7().String(), nil), http.StatusNotFound, errs.NotFound)
	a.expectProblem(a.send(http.MethodGet, "/ledger/v1/holders/"+person.Id.String()+"?min_version=2", nil), http.StatusConflict, errs.Conflict)
}

func (a *catalogAPI) assertHolderPages(person, company ledgerrest.Holder) {
	a.t.Helper()
	var first, second, companies ledgerrest.HolderList
	a.expect(a.send(http.MethodGet, "/ledger/v1/holders?limit=1", nil), http.StatusOK, &first)
	if len(first.Data) != 1 || first.Data[0].Id != company.Id || !first.Page.HasMore {
		a.t.Fatalf("first page = %+v", first)
	}
	a.expect(a.send(http.MethodGet, "/ledger/v1/holders?limit=1&cursor="+*first.Page.NextCursor, nil), http.StatusOK, &second)
	if len(second.Data) != 1 || second.Data[0].Id != person.Id {
		a.t.Fatalf("second page = %+v", second)
	}
	a.expect(a.send(http.MethodGet, "/ledger/v1/holders?type=company", nil), http.StatusOK, &companies)
	for _, holder := range companies.Data {
		if holder.Type != ledgerrest.Company {
			a.t.Fatalf("type filter returned %+v", holder)
		}
	}
	a.expectProblem(a.send(http.MethodGet, "/ledger/v1/holders?type=trust", nil), http.StatusBadRequest, errs.ValidationFailed)
}

func (a *catalogAPI) assertHolderUpdates(person ledgerrest.Holder, cpf string) {
	a.t.Helper()
	path := "/ledger/v1/holders/" + person.Id.String()
	inactive, rename := ledgerrest.HolderStatusInactive, "Maria Silva"
	var updated ledgerrest.Holder
	a.expect(a.send(http.MethodPatch, path, ledgerrest.UpdateHolderRequest{Status: &inactive, Name: &rename}), http.StatusOK, &updated)
	if updated.Status != inactive || updated.Name != rename || updated.Version != 2 || updated.Document != cpf {
		a.t.Fatalf("updated = %+v", updated)
	}
	a.expect(a.send(http.MethodPatch, path, ledgerrest.UpdateHolderRequest{Name: &rename}), http.StatusOK, &updated)
	if updated.Version != 2 {
		a.t.Fatalf("an unchanged update must keep the version: %d", updated.Version)
	}
	a.expectProblem(a.send(http.MethodPatch, path, `{}`), http.StatusBadRequest, errs.ValidationFailed)
	a.expectProblem(a.send(http.MethodPatch, path, `{"document":"52998224725"}`), http.StatusBadRequest, errs.ValidationFailed)
	a.expectProblem(a.send(http.MethodPatch, "/ledger/v1/holders/"+ids.NewV7().String(), ledgerrest.UpdateHolderRequest{Name: &rename}), http.StatusNotFound, errs.NotFound)

	events := a.listOutbox(person.Id.String())
	if len(events) != 2 || events[0].eventType != "kura.holder.created.v1" || events[1].eventType != "kura.holder.updated.v1" ||
		events[0].topic != "kura.holder.v1" || events[1].version != 2 {
		a.t.Fatalf("holder events = %+v", events)
	}
	var payload ledgerrest.Holder
	if err := json.Unmarshal(events[1].payload, &payload); err != nil || payload.Id != person.Id || payload.Status != inactive {
		a.t.Fatalf("payload = %s (%v)", events[1].payload, err)
	}
}

func TestHolderDocumentsAreValidatedUniqueAndNeverEchoed(t *testing.T) {
	api := newCatalogAPI(t)
	cpf := generateCPF()
	api.createHolder(cpf, ledgerrest.Individual, "Maria")

	duplicate := api.send(http.MethodPost, "/ledger/v1/holders", ledgerrest.CreateHolderRequest{Document: formatCPF(cpf), Type: ledgerrest.Individual, Name: "Again"})
	api.expectProblem(duplicate, http.StatusConflict, errs.Conflict)
	api.assertNoDocument(duplicate, cpf)

	wrongDigit := cpf[:10] + fmt.Sprint((int(cpf[10]-'0')+1)%10)
	cases := map[string]struct {
		body   string
		field  string
		secret string
	}{
		"check digit":    {`{"document":"` + wrongDigit + `","type":"individual","name":"x"}`, "document", wrongDigit},
		"cpf as company": {`{"document":"` + cpf + `","type":"company","name":"x"}`, "document", cpf},
		"unknown type":   {`{"document":"` + cpf + `","type":"trust","name":"x"}`, "type", cpf},
		"missing name":   {`{"document":"` + cpf + `","type":"individual"}`, "name", cpf},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			response := api.send(http.MethodPost, "/ledger/v1/holders", tc.body)
			problem := api.expectProblem(response, http.StatusBadRequest, errs.ValidationFailed)
			if len(problem.Errors) != 1 || problem.Errors[0].Field != tc.field {
				t.Fatalf("errors = %+v", problem.Errors)
			}
			api.assertNoDocument(response, tc.secret)
		})
	}
}

func TestAccountsAreLinkedToHoldersAndListedByHolder(t *testing.T) {
	api := newCatalogAPI(t)
	ledger := api.createLedger(ids.NewV7().String())
	holder := api.createHolder(generateCPF(), ledgerrest.Individual, "Maria")
	other := api.createHolder(generateCPF(), ledgerrest.Individual, "João")

	linked := api.createAccount(ledgerrest.CreateAccountRequest{LedgerId: ledger.Id, Alias: "@linked", Name: "Linked", HolderId: &holder.Id})
	if linked.HolderId == nil || *linked.HolderId != holder.Id {
		t.Fatalf("linked = %+v", linked)
	}
	later := api.createAccount(ledgerrest.CreateAccountRequest{LedgerId: ledger.Id, Alias: "@later", Name: "Later"})
	if later.HolderId != nil {
		t.Fatalf("later = %+v", later)
	}
	var updated ledgerrest.Account
	api.expect(api.send(http.MethodPatch, "/ledger/v1/accounts/"+later.Id.String(), ledgerrest.UpdateAccountRequest{HolderId: &holder.Id}), http.StatusOK, &updated)
	if updated.HolderId == nil || *updated.HolderId != holder.Id || updated.Version != 2 {
		t.Fatalf("updated = %+v", updated)
	}
	api.createAccount(ledgerrest.CreateAccountRequest{LedgerId: ledger.Id, Alias: "@other", Name: "Other", HolderId: &other.Id})

	api.assertHolderAccountPages(holder, later, linked)
	api.assertUnknownHolderIsRefused(ledger, linked)

	events := api.listOutbox(later.Id.String())
	var payload ledgerrest.Account
	if len(events) != 2 || events[1].eventType != "kura.account.updated.v1" {
		t.Fatalf("account events = %+v", events)
	}
	if err := json.Unmarshal(events[1].payload, &payload); err != nil || payload.HolderId == nil || *payload.HolderId != holder.Id {
		t.Fatalf("payload = %s (%v)", events[1].payload, err)
	}
}

func (a *catalogAPI) assertHolderAccountPages(holder ledgerrest.Holder, newest, oldest ledgerrest.Account) {
	a.t.Helper()
	for _, path := range []string{"/ledger/v1/accounts?holder_id=" + holder.Id.String() + "&", "/ledger/v1/holders/" + holder.Id.String() + "/accounts?"} {
		var page1, page2 ledgerrest.AccountList
		a.expect(a.send(http.MethodGet, path+"limit=1", nil), http.StatusOK, &page1)
		if len(page1.Data) != 1 || page1.Data[0].Id != newest.Id || !page1.Page.HasMore {
			a.t.Fatalf("%s page 1 = %+v", path, page1)
		}
		a.expect(a.send(http.MethodGet, path+"limit=1&cursor="+*page1.Page.NextCursor, nil), http.StatusOK, &page2)
		if len(page2.Data) != 1 || page2.Data[0].Id != oldest.Id || page2.Page.HasMore {
			a.t.Fatalf("%s page 2 = %+v", path, page2)
		}
	}
	var empty ledgerrest.AccountList
	a.expect(a.send(http.MethodGet, "/ledger/v1/accounts?holder_id="+ids.NewV7().String(), nil), http.StatusOK, &empty)
	if len(empty.Data) != 0 {
		a.t.Fatalf("unknown holder filter = %+v", empty.Data)
	}
	a.expectProblem(a.send(http.MethodGet, "/ledger/v1/accounts?holder_id=not-a-uuid", nil), http.StatusBadRequest, errs.ValidationFailed)
	a.expectProblem(a.send(http.MethodGet, "/ledger/v1/holders/"+ids.NewV7().String()+"/accounts", nil), http.StatusNotFound, errs.NotFound)
}

func (a *catalogAPI) assertUnknownHolderIsRefused(ledger ledgerrest.Ledger, account ledgerrest.Account) {
	a.t.Helper()
	unknown := ledgerrest.Id(ids.NewV7())
	a.expectProblem(a.send(http.MethodPost, "/ledger/v1/accounts", ledgerrest.CreateAccountRequest{LedgerId: ledger.Id, Alias: "@ghost", Name: "Ghost", HolderId: &unknown}), http.StatusUnprocessableEntity, holdersapi.ErrUnknownHolder)
	a.expectProblem(a.send(http.MethodPatch, "/ledger/v1/accounts/"+account.Id.String(), ledgerrest.UpdateAccountRequest{HolderId: &unknown}), http.StatusUnprocessableEntity, holdersapi.ErrUnknownHolder)
}

func TestHoldersStayInsideTheirTenant(t *testing.T) {
	owner, intruder := newTenantAPI(t, tenantSchemaA), newTenantAPI(t, tenantSchemaB)
	cpf := generateCPF()
	holder := owner.createHolder(cpf, ledgerrest.Individual, "Maria")
	ownerLedger := owner.createLedger(ids.NewV7().String())
	owner.createAccount(ledgerrest.CreateAccountRequest{LedgerId: ownerLedger.Id, Alias: "@owner", Name: "Owner", HolderId: &holder.Id})

	intruder.expectProblem(intruder.send(http.MethodGet, "/ledger/v1/holders/"+holder.Id.String(), nil), http.StatusNotFound, errs.NotFound)
	intruder.expectProblem(intruder.send(http.MethodGet, "/ledger/v1/holders/"+holder.Id.String()+"/accounts", nil), http.StatusNotFound, errs.NotFound)
	rename := "Stolen"
	intruder.expectProblem(intruder.send(http.MethodPatch, "/ledger/v1/holders/"+holder.Id.String(), ledgerrest.UpdateHolderRequest{Name: &rename}), http.StatusNotFound, errs.NotFound)
	var holders ledgerrest.HolderList
	intruder.expect(intruder.send(http.MethodGet, "/ledger/v1/holders?limit=200", nil), http.StatusOK, &holders)
	for _, seen := range holders.Data {
		if seen.Id == holder.Id {
			t.Fatal("the intruder lists the owner's holder")
		}
	}
	var accounts ledgerrest.AccountList
	intruder.expect(intruder.send(http.MethodGet, "/ledger/v1/accounts?holder_id="+holder.Id.String(), nil), http.StatusOK, &accounts)
	if len(accounts.Data) != 0 {
		t.Fatalf("the intruder lists %d accounts of the owner's holder", len(accounts.Data))
	}
	intruderLedger := intruder.createLedger(ids.NewV7().String())
	intruder.expectProblem(intruder.send(http.MethodPost, "/ledger/v1/accounts", ledgerrest.CreateAccountRequest{LedgerId: intruderLedger.Id, Alias: "@steal", Name: "Steal", HolderId: &holder.Id}), http.StatusUnprocessableEntity, holdersapi.ErrUnknownHolder)

	same := intruder.createHolder(cpf, ledgerrest.Individual, "Maria in another tenant")
	if same.Id == holder.Id {
		t.Fatal("a document must be unique per tenant, not across tenants")
	}
}

func TestAccountCannotPointAtAHolderOfAnotherTenantInTheSameSchema(t *testing.T) {
	ctx := context.Background()
	owner := seedTenant(t, shared, tenantSchemaA)
	intruder := seedTenant(t, shared, tenantSchemaA)
	admin := connect(t, shared.adminURL)
	ownerHolder := queryStrings(t, admin, "SELECT id::text FROM tenant_a_holders.holders WHERE tenant_id = $1", owner)
	intruderLedger := queryStrings(t, admin, "SELECT id::text FROM tenant_a_catalog.ledgers WHERE tenant_id = $1", intruder)
	if len(ownerHolder) != 1 || len(intruderLedger) != 1 {
		t.Fatalf("seed: holders %v, ledgers %v", ownerHolder, intruderLedger)
	}

	tx := beginScoped(t, connect(t, shared.appURL), tenantSchemaA, intruder)
	if n := countRows(t, tx, "holders"); n != 1 {
		t.Fatalf("the intruder sees %d holders, want only its own", n)
	}
	_, err := tx.Exec(ctx, "INSERT INTO accounts (id, tenant_id, ledger_id, alias, holder_id) VALUES ($1, $2, $3, 'steal', $4)",
		ids.NewV7().String(), intruder, intruderLedger[0], ownerHolder[0])
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != codeForeignKeyViolation || pgErr.ConstraintName != "accounts_holder_fk" {
		t.Fatalf("want accounts_holder_fk violation, got %v", err)
	}
}

func TestHolderRoutesNeedTheirScopes(t *testing.T) {
	api := newCatalogAPI(t)
	holder := api.createHolder(generateCPF(), ledgerrest.Individual, "Maria")
	cases := []struct {
		name         string
		method, path string
		scope        auth.Permission
		status       int
	}{
		{"read scope reads", http.MethodGet, "/ledger/v1/holders", httpkit.ScopeHoldersRead, http.StatusOK},
		{"read scope cannot write", http.MethodPost, "/ledger/v1/holders", httpkit.ScopeHoldersRead, http.StatusForbidden},
		{"holder accounts need the accounts scope", http.MethodGet, "/ledger/v1/holders/" + holder.Id.String() + "/accounts", httpkit.ScopeHoldersRead, http.StatusForbidden},
		{"accounts scope lists holder accounts", http.MethodGet, "/ledger/v1/holders/" + holder.Id.String() + "/accounts", httpkit.ScopeAccountsRead, http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{"document":"52998224725","type":"individual","name":"x"}`))
			req.Header.Set("Authorization", "Bearer "+authtest.BuildToken(api.tenant.ID, string(tc.scope)))
			rec := httptest.NewRecorder()
			router := api.router
			if tc.method == http.MethodGet {
				api.projectOutbox()
				router = api.query
			}
			router.ServeHTTP(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.status, rec.Body)
			}
		})
	}
}

func TestEmptyQueryFilterIsRefusedInsteadOfIgnored(t *testing.T) {
	api := newCatalogAPI(t)
	ledger := api.createLedger(ids.NewV7().String())
	api.createAccount(ledgerrest.CreateAccountRequest{LedgerId: ledger.Id, Alias: "@unfiltered", Name: "Unfiltered"})

	for path, field := range map[string]string{
		"/ledger/v1/accounts?holder_id=":                                  "holder_id",
		"/ledger/v1/accounts?ledger_id=" + ledger.Id.String() + "&alias=": "alias",
		"/ledger/v1/holders?status=":                                      "status",
		"/ledger/v1/ledgers?cursor=":                                      "cursor",
	} {
		problem := api.expectProblem(api.send(http.MethodGet, path, nil), http.StatusBadRequest, errs.ValidationFailed)
		if len(problem.Errors) != 1 || problem.Errors[0].Field != field || problem.Errors[0].Code != errs.InvalidField.Code {
			t.Fatalf("%s errors = %+v", path, problem.Errors)
		}
	}
}
