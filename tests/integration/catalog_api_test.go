//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	ledgerrest "github.com/kumi-blocks/kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"

	catalogpg "github.com/kumi-blocks/kura/internal/catalog/adapters/postgres"
	"github.com/kumi-blocks/kura/internal/catalog/command"
	"github.com/kumi-blocks/kura/internal/catalog/domain"
	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
	projectionpg "github.com/kumi-blocks/kura/internal/projection/adapters/postgres"
	"github.com/kumi-blocks/kura/internal/projection/projector"
)

type catalogAPI struct {
	t         *testing.T
	router    http.Handler
	query     http.Handler
	db        *postgres.DB
	readDB    *postgres.DB
	readStore *projectionpg.Store
	projector *projector.Projector
	tenant    tenancy.Tenant
}

type catalogResponse struct {
	status  int
	body    []byte
	headers http.Header
}

type catalogOutboxRow struct {
	eventType string
	topic     string
	version   int64
	payload   []byte
}

func newCatalogAPI(t *testing.T) *catalogAPI {
	t.Helper()
	resolver := sharedTenants.Resolver
	tenant := sharedTenants.FindTenant(t, tenantSchemaA)
	pool, err := pgxpool.New(context.Background(), shared.appURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	db := postgres.NewDB(pool, postgres.WithSchemaSuffixes("ledger", "catalog", "holders"))
	logger := slog.New(slog.DiscardHandler)
	authenticate := newAuthentication(t, resolver, logger)
	router := httpkit.NewRouter(logger, authenticate, &bootstrap.APIServer{
		CatalogRoutes: bootstrap.NewCatalogRoutes(db, logger),
		HolderRoutes:  bootstrap.NewHolderRoutes(db, logger),
	})
	readDB := postgres.NewDB(pool, postgres.WithSchemaSuffixes("read"))
	queryRouter := httpkit.NewRouter(logger, authenticate, &bootstrap.APIServer{QueryRoutes: bootstrap.NewQueryRoutes(readDB, logger)})
	p, err := projector.New(projectionpg.NewStore(readDB), clock.System(), logger)
	if err != nil {
		t.Fatal(err)
	}
	return &catalogAPI{t: t, router: router, query: queryRouter, db: db, readDB: readDB, readStore: projectionpg.NewStore(readDB), projector: p, tenant: tenant}
}

// projectOutbox applies the tenant's outbox to its read model, as the relay and the projector would, so that a GET
// sent after a write sees it. The inbox makes it apply each event once; an event the projector cannot read, which
// the consumer would send to the dead letter topic, is skipped.
func (a *catalogAPI) projectOutbox() {
	a.t.Helper()
	ctx := tenancy.WithTenant(context.Background(), a.tenant)
	var events []cloudevent.Event
	err := a.db.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, aggregate_type, aggregate_version, event_type, payload, created_at FROM outbox ORDER BY created_at`)
		if err != nil {
			return err
		}
		events, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (cloudevent.Event, error) {
			var e cloudevent.Event
			scanErr := row.Scan(&e.ID, &e.AggregateType, &e.AggregateVersion, &e.Type, &e.Data, &e.Time)
			return e, scanErr
		})
		return err
	})
	if err != nil {
		a.t.Fatal(err)
	}
	for _, event := range events {
		_, err := a.readStore.ProcessOnce(ctx, "integration-catalog", event.ID, func(ctx context.Context) error {
			return a.projector.HandleEvent(ctx, event)
		})
		if err != nil && !errors.Is(err, projector.ErrInvalidEvent) {
			a.t.Fatalf("project %s %s: %v", event.Type, event.ID, err)
		}
	}
}

func (a *catalogAPI) send(method, path string, body any) catalogResponse {
	a.t.Helper()
	var reader io.Reader
	switch v := body.(type) {
	case nil:
	case string:
		reader = bytes.NewBufferString(v)
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			a.t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, reader)
	setToken(req, a.tenant)
	rec := httptest.NewRecorder()
	router := a.router
	if method == http.MethodGet {
		a.projectOutbox()
		router = a.query
	}
	router.ServeHTTP(rec, req)
	return catalogResponse{status: rec.Code, body: rec.Body.Bytes(), headers: rec.Header()}
}

func (a *catalogAPI) expect(response catalogResponse, status int, dst any) {
	a.t.Helper()
	if response.status != status {
		a.t.Fatalf("status = %d, want %d: %s", response.status, status, response.body)
	}
	if dst != nil {
		if err := json.Unmarshal(response.body, dst); err != nil {
			a.t.Fatal(err)
		}
	}
}

func (a *catalogAPI) expectProblem(response catalogResponse, status int, code errs.Definition) errs.Problem {
	a.t.Helper()
	var problem errs.Problem
	a.expect(response, status, &problem)
	if problem.Code != code.Code {
		a.t.Fatalf("code = %s, want %s: %s", problem.Code, code.Code, response.body)
	}
	return problem
}

func (a *catalogAPI) createLedger(name string) ledgerrest.Ledger {
	a.t.Helper()
	var ledger ledgerrest.Ledger
	a.expect(a.send(http.MethodPost, "/ledger/v1/ledgers", ledgerrest.CreateLedgerRequest{Name: name}), http.StatusCreated, &ledger)
	return ledger
}

func (a *catalogAPI) createAccount(request ledgerrest.CreateAccountRequest) ledgerrest.Account {
	a.t.Helper()
	var account ledgerrest.Account
	a.expect(a.send(http.MethodPost, "/ledger/v1/accounts", request), http.StatusCreated, &account)
	return account
}

func (a *catalogAPI) ensureAsset(code string) {
	a.t.Helper()
	response := a.send(http.MethodPost, "/ledger/v1/assets", ledgerrest.CreateAssetRequest{Code: code, Name: code, Scale: 2})
	if response.status != http.StatusCreated && response.status != http.StatusConflict {
		a.t.Fatalf("create asset %s: %d %s", code, response.status, response.body)
	}
}

func (a *catalogAPI) execTenant(sql string, args ...any) {
	a.t.Helper()
	ctx := context.Background()
	tx := beginScoped(a.t, connect(a.t, shared.appURL), tenantSchemaA, a.tenant.ID.String())
	if _, err := tx.Exec(ctx, sql, args...); err != nil {
		a.t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		a.t.Fatal(err)
	}
}

func (a *catalogAPI) listOutbox(aggregateID string) []catalogOutboxRow {
	a.t.Helper()
	ctx := context.Background()
	tx := beginScoped(a.t, connect(a.t, shared.appURL), tenantSchemaA, a.tenant.ID.String())
	rows, err := tx.Query(ctx, "SELECT event_type, topic, aggregate_version, payload FROM outbox WHERE aggregate_id = $1 ORDER BY aggregate_version, created_at", aggregateID)
	if err != nil {
		a.t.Fatal(err)
	}
	defer rows.Close()
	var result []catalogOutboxRow
	for rows.Next() {
		var row catalogOutboxRow
		if err := rows.Scan(&row.eventType, &row.topic, &row.version, &row.payload); err != nil {
			a.t.Fatal(err)
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		a.t.Fatal(err)
	}
	return result
}

func (a *catalogAPI) updateStatus(accountID ledgerrest.Id, status ledgerrest.AccountStatus) catalogResponse {
	return a.send(http.MethodPatch, "/ledger/v1/accounts/"+accountID.String(), ledgerrest.UpdateAccountRequest{Status: &status})
}

func TestLedgersAreCreatedReadAndPagedByCursor(t *testing.T) {
	api := newCatalogAPI(t)
	prefix := ids.NewV7().String()
	created := make([]ledgerrest.Ledger, 0, 3)
	for _, suffix := range []string{"a", "b", "c"} {
		created = append(created, api.createLedger(prefix+suffix))
	}
	if created[0].Version != 1 {
		t.Fatalf("version = %d", created[0].Version)
	}

	var fetched ledgerrest.Ledger
	api.expect(api.send(http.MethodGet, "/ledger/v1/ledgers/"+created[1].Id.String(), nil), http.StatusOK, &fetched)
	if fetched.Name != prefix+"b" {
		t.Fatalf("name = %q", fetched.Name)
	}

	var first, second ledgerrest.LedgerList
	api.expect(api.send(http.MethodGet, "/ledger/v1/ledgers?limit=2", nil), http.StatusOK, &first)
	if len(first.Data) != 2 || !first.Page.HasMore || first.Page.NextCursor == nil {
		t.Fatalf("first page = %+v", first.Page)
	}
	if first.Data[0].Id != created[2].Id || first.Data[1].Id != created[1].Id {
		t.Fatal("ledgers are not newest first")
	}
	api.expect(api.send(http.MethodGet, "/ledger/v1/ledgers?limit=2&cursor="+*first.Page.NextCursor, nil), http.StatusOK, &second)
	if len(second.Data) == 0 || second.Data[0].Id != created[0].Id {
		t.Fatalf("second page starts at %v", second.Data)
	}

	api.expectProblem(api.send(http.MethodPost, "/ledger/v1/ledgers", ledgerrest.CreateLedgerRequest{Name: prefix + "a"}), http.StatusConflict, errs.Conflict)
	api.expectProblem(api.send(http.MethodGet, "/ledger/v1/ledgers/"+ids.NewV7().String(), nil), http.StatusNotFound, errs.NotFound)
	behind := api.send(http.MethodGet, "/ledger/v1/ledgers/"+created[0].Id.String()+"?min_version=2", nil)
	api.expectProblem(behind, http.StatusConflict, errs.Conflict)
	if behind.headers.Get("Retry-After") == "" {
		t.Fatal("Retry-After is missing")
	}
	api.expectProblem(api.send(http.MethodGet, "/ledger/v1/ledgers?cursor=bm90LWEtY3Vyc29y", nil), http.StatusBadRequest, errs.InvalidCursor)
	api.expectProblem(api.send(http.MethodGet, "/ledger/v1/ledgers?limit=201", nil), http.StatusBadRequest, errs.ValidationFailed)
}

func TestRequestBodiesRejectUnknownAndInvalidFields(t *testing.T) {
	api := newCatalogAPI(t)
	cases := map[string]struct {
		path, body string
		fields     []string
	}{
		"unknown field":  {"/ledger/v1/ledgers", `{"name":"x","color":"blue"}`, []string{"color"}},
		"missing name":   {"/ledger/v1/ledgers", `{}`, []string{"name"}},
		"wrong type":     {"/ledger/v1/assets", `{"code":"BRL","name":"Real","scale":"two"}`, []string{"scale"}},
		"missing scale":  {"/ledger/v1/assets", `{"code":"BRL","name":"Real"}`, []string{"scale"}},
		"bad asset code": {"/ledger/v1/assets", `{"code":"brl","name":"Real","scale":2}`, []string{"code"}},
		"bad side":       {"/ledger/v1/accounts", `{"ledger_id":"` + ids.NewV7().String() + `","alias":"a","name":"a","normal_side":"up"}`, []string{"normal_side"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			problem := api.expectProblem(api.send(http.MethodPost, tc.path, tc.body), http.StatusBadRequest, errs.ValidationFailed)
			if len(problem.Errors) != len(tc.fields) {
				t.Fatalf("errors = %+v", problem.Errors)
			}
			for i, field := range tc.fields {
				if problem.Errors[i].Field != field || problem.Errors[i].Code != errs.InvalidField.Code {
					t.Fatalf("errors[%d] = %+v, want field %s", i, problem.Errors[i], field)
				}
			}
		})
	}
}

func TestAssetsAreRegisteredOnceAndReadByCode(t *testing.T) {
	api := newCatalogAPI(t)
	metadata := ledgerrest.Metadata{"issuer": "bcb"}
	code := "T" + strings.ToUpper(strings.ReplaceAll(ids.NewV7().String(), "-", "")[20:32])
	var asset ledgerrest.Asset
	api.expect(api.send(http.MethodPost, "/ledger/v1/assets", ledgerrest.CreateAssetRequest{Code: code, Name: "Dollar", Scale: 2, Metadata: &metadata}), http.StatusCreated, &asset)
	if asset.Version != 1 || asset.Metadata == nil || (*asset.Metadata)["issuer"] != "bcb" {
		t.Fatalf("asset = %+v", asset)
	}
	api.expectProblem(api.send(http.MethodPost, "/ledger/v1/assets", ledgerrest.CreateAssetRequest{Code: code, Name: "Again", Scale: 2}), http.StatusConflict, errs.Conflict)

	var fetched ledgerrest.Asset
	api.expect(api.send(http.MethodGet, "/ledger/v1/assets/"+code, nil), http.StatusOK, &fetched)
	if fetched.Id != asset.Id {
		t.Fatalf("fetched %s, want %s", fetched.Id, asset.Id)
	}
	api.expectProblem(api.send(http.MethodGet, "/ledger/v1/assets/ZZZ", nil), http.StatusNotFound, errs.NotFound)

	var list ledgerrest.AssetList
	api.expect(api.send(http.MethodGet, "/ledger/v1/assets", nil), http.StatusOK, &list)
	if len(list.Data) == 0 {
		t.Fatal("asset list is empty")
	}
	if events := api.listOutbox(asset.Id.String()); len(events) != 1 || events[0].eventType != "kura.asset.created.v1" || events[0].topic != "kura.asset.v1" {
		t.Fatalf("asset events = %+v", events)
	}
}

func TestAccountsAreOpenedListedAndFilteredWithCursor(t *testing.T) {
	api := newCatalogAPI(t)
	ledger := api.createLedger(ids.NewV7().String())
	other := api.createLedger(ids.NewV7().String())
	externalID := "customer-" + ids.NewV7().String()
	first := api.createAccount(ledgerrest.CreateAccountRequest{LedgerId: ledger.Id, Alias: "@one", Name: "One", ExternalId: &externalID})
	api.createAccount(ledgerrest.CreateAccountRequest{LedgerId: ledger.Id, Alias: "@two", Name: "Two"})
	api.createAccount(ledgerrest.CreateAccountRequest{LedgerId: ledger.Id, Alias: "@three", Name: "Three"})
	api.createAccount(ledgerrest.CreateAccountRequest{LedgerId: other.Id, Alias: "@one", Name: "Other"})

	if first.Status != ledgerrest.AccountStatusActive || first.NormalSide != ledgerrest.NormalSide("credit") || first.AllowOverdraft || first.Version != 1 {
		t.Fatalf("defaults = %+v", first)
	}
	api.expectProblem(api.send(http.MethodPost, "/ledger/v1/accounts", ledgerrest.CreateAccountRequest{LedgerId: ledger.Id, Alias: "@one", Name: "Dup"}), http.StatusConflict, errs.Conflict)
	api.expectProblem(api.send(http.MethodPost, "/ledger/v1/accounts", ledgerrest.CreateAccountRequest{LedgerId: ledgerrest.Id(ids.NewV7()), Alias: "@x", Name: "X"}), http.StatusUnprocessableEntity, domain.ErrUnknownLedger)

	api.assertAccountPages(ledger, other, first)
	api.assertAccountFilters(first, other, externalID)

	var fetched ledgerrest.Account
	api.expect(api.send(http.MethodGet, "/ledger/v1/accounts/"+first.Id.String(), nil), http.StatusOK, &fetched)
	if fetched.ExternalId == nil || *fetched.ExternalId != externalID {
		t.Fatalf("fetched = %+v", fetched)
	}
	api.expectProblem(api.send(http.MethodGet, "/ledger/v1/accounts/not-a-uuid", nil), http.StatusBadRequest, errs.ValidationFailed)

	events := api.listOutbox(first.Id.String())
	if len(events) != 1 || events[0].eventType != "kura.account.created.v1" || events[0].topic != "kura.account.v1" || events[0].version != 1 {
		t.Fatalf("account events = %+v", events)
	}
	var payload ledgerrest.Account
	if err := json.Unmarshal(events[0].payload, &payload); err != nil || payload.Id != first.Id || payload.Alias != "@one" {
		t.Fatalf("payload = %s (%v)", events[0].payload, err)
	}
}

func (a *catalogAPI) assertAccountPages(ledger, other ledgerrest.Ledger, first ledgerrest.Account) {
	a.t.Helper()
	filter := "/ledger/v1/accounts?ledger_id=" + ledger.Id.String()
	var page1, page2 ledgerrest.AccountList
	a.expect(a.send(http.MethodGet, filter+"&limit=2", nil), http.StatusOK, &page1)
	if len(page1.Data) != 2 || !page1.Page.HasMore {
		a.t.Fatalf("page 1 = %d items, %+v", len(page1.Data), page1.Page)
	}
	a.expect(a.send(http.MethodGet, filter+"&limit=2&cursor="+*page1.Page.NextCursor, nil), http.StatusOK, &page2)
	if len(page2.Data) != 1 || page2.Page.HasMore || page2.Data[0].Id != first.Id {
		a.t.Fatalf("page 2 = %+v", page2)
	}
	a.expectProblem(a.send(http.MethodGet, "/ledger/v1/accounts?ledger_id="+other.Id.String()+"&limit=2&cursor="+*page1.Page.NextCursor, nil), http.StatusBadRequest, errs.InvalidCursor)
}

func (a *catalogAPI) assertAccountFilters(first ledgerrest.Account, other ledgerrest.Ledger, externalID string) {
	a.t.Helper()
	var byExternal, byAlias ledgerrest.AccountList
	a.expect(a.send(http.MethodGet, "/ledger/v1/accounts?external_id="+externalID, nil), http.StatusOK, &byExternal)
	if len(byExternal.Data) != 1 || byExternal.Data[0].Id != first.Id {
		a.t.Fatalf("by external_id = %+v", byExternal.Data)
	}
	a.expect(a.send(http.MethodGet, "/ledger/v1/accounts?alias=@one&ledger_id="+other.Id.String(), nil), http.StatusOK, &byAlias)
	if len(byAlias.Data) != 1 || byAlias.Data[0].Name != "Other" {
		a.t.Fatalf("by alias = %+v", byAlias.Data)
	}
}

func TestAccountStatusFollowsTheApprovedTransitions(t *testing.T) {
	api := newCatalogAPI(t)
	api.ensureAsset("BRL")
	ledger := api.createLedger(ids.NewV7().String())
	account := api.createAccount(ledgerrest.CreateAccountRequest{LedgerId: ledger.Id, Alias: "@status", Name: "Status"})

	var updated ledgerrest.Account
	api.expect(api.updateStatus(account.Id, ledgerrest.AccountStatusBlocked), http.StatusOK, &updated)
	if updated.Status != ledgerrest.AccountStatusBlocked || updated.Version != 2 {
		t.Fatalf("blocked = %+v", updated)
	}
	api.expect(api.updateStatus(account.Id, ledgerrest.AccountStatusActive), http.StatusOK, &updated)
	api.expect(api.updateStatus(account.Id, ledgerrest.AccountStatusActive), http.StatusOK, &updated)
	if updated.Version != 3 {
		t.Fatalf("a repeated status must not change the version: %d", updated.Version)
	}
	rename := "Renamed"
	api.expect(api.send(http.MethodPatch, "/ledger/v1/accounts/"+account.Id.String(), ledgerrest.UpdateAccountRequest{Name: &rename}), http.StatusOK, &updated)
	if updated.Name != rename || updated.Version != 4 {
		t.Fatalf("renamed = %+v", updated)
	}
	api.expectProblem(api.send(http.MethodPatch, "/ledger/v1/accounts/"+account.Id.String(), `{}`), http.StatusBadRequest, errs.ValidationFailed)

	api.execTenant(`INSERT INTO balance_keys (id, tenant_id, account_id, asset_code) VALUES ($1, current_setting('kumi.tenant_id')::uuid, $2, 'BRL')`, ids.NewV7(), account.Id.String())
	api.execTenant(`INSERT INTO balances (account_id, asset_code, balance_key, tenant_id, posted, version) VALUES ($1, 'BRL', 'default', current_setting('kumi.tenant_id')::uuid, 100, 1)`, account.Id.String())
	api.expectProblem(api.updateStatus(account.Id, ledgerrest.AccountStatusClosed), http.StatusUnprocessableEntity, domain.ErrAccountHasPendingBalanceOrHolds)

	api.execTenant(`UPDATE balances SET posted = 0, on_hold = 10 WHERE account_id = $1`, account.Id.String())
	api.execTenant(`INSERT INTO holds (id, tenant_id, ledger_id, account_id, asset_code, balance_key, amount, balance_version)
		VALUES ($1, current_setting('kumi.tenant_id')::uuid, $2, $3, 'BRL', 'default', 10, 1)`, ids.NewV7(), ledger.Id.String(), account.Id.String())
	api.expectProblem(api.updateStatus(account.Id, ledgerrest.AccountStatusClosed), http.StatusUnprocessableEntity, domain.ErrAccountHasPendingBalanceOrHolds)

	api.execTenant(`UPDATE holds SET status = 'canceled', settled_at = now() WHERE account_id = $1`, account.Id.String())
	api.execTenant(`UPDATE balances SET on_hold = 0 WHERE account_id = $1`, account.Id.String())
	api.expect(api.updateStatus(account.Id, ledgerrest.AccountStatusClosed), http.StatusOK, &updated)
	if updated.Status != ledgerrest.AccountStatusClosed || updated.Version != 5 {
		t.Fatalf("closed = %+v", updated)
	}
	for _, status := range []ledgerrest.AccountStatus{ledgerrest.AccountStatusActive, ledgerrest.AccountStatusBlocked, ledgerrest.AccountStatusClosed} {
		api.expectProblem(api.updateStatus(account.Id, status), http.StatusConflict, domain.ErrInvalidAccountStatusTransition)
	}
	api.expectProblem(api.updateStatus(ledgerrest.Id(ids.NewV7()), ledgerrest.AccountStatusBlocked), http.StatusNotFound, errs.NotFound)

	wantEvents := []string{
		"kura.account.created.v1", "kura.account.status_changed.v1", "kura.account.status_changed.v1",
		"kura.account.updated.v1", "kura.account.status_changed.v1",
	}
	events := api.listOutbox(account.Id.String())
	if len(events) != len(wantEvents) {
		t.Fatalf("events = %+v", events)
	}
	for i, want := range wantEvents {
		if events[i].eventType != want || events[i].version != int64(i+1) {
			t.Fatalf("event %d = %s v%d, want %s v%d", i, events[i].eventType, events[i].version, want, i+1)
		}
	}
}

func TestAccountEventIsRolledBackWithTheChange(t *testing.T) {
	api := newCatalogAPI(t)
	ledger := api.createLedger(ids.NewV7().String())
	store := catalogpg.NewStore(api.db)
	createAccount := command.NewCreateAccount(store, store, store, ids.NewGenerator(clock.System()))
	ctx := tenancy.WithTenant(context.Background(), api.tenant)
	abort := errors.New("abort after the event")

	var created domain.Account
	err := store.RunInTx(ctx, func(ctx context.Context) error {
		var createErr error
		created, createErr = createAccount.Execute(ctx, command.CreateAccountInput{LedgerID: ids.UUID(ledger.Id), Alias: "@rollback", Name: "Rollback"})
		if createErr != nil {
			return createErr
		}
		return abort
	})
	if !errors.Is(err, abort) || created.ID.IsNil() {
		t.Fatalf("err = %v, created = %s", err, created.ID)
	}
	api.expectProblem(api.send(http.MethodGet, "/ledger/v1/accounts/"+created.ID.String(), nil), http.StatusNotFound, errs.NotFound)
	if events := api.listOutbox(created.ID.String()); len(events) != 0 {
		t.Fatalf("events after rollback = %+v", events)
	}

	committed, err := createAccount.Execute(ctx, command.CreateAccountInput{LedgerID: ids.UUID(ledger.Id), Alias: "@rollback", Name: "Committed"})
	if err != nil {
		t.Fatal(err)
	}
	if events := api.listOutbox(committed.ID.String()); len(events) != 1 {
		t.Fatalf("events after commit = %+v", events)
	}
}

func TestFailedCloseLeavesNoEvent(t *testing.T) {
	api := newCatalogAPI(t)
	api.ensureAsset("BRL")
	ledger := api.createLedger(ids.NewV7().String())
	account := api.createAccount(ledgerrest.CreateAccountRequest{LedgerId: ledger.Id, Alias: "@funded", Name: "Funded"})
	api.execTenant(`INSERT INTO balance_keys (id, tenant_id, account_id, asset_code) VALUES ($1, current_setting('kumi.tenant_id')::uuid, $2, 'BRL')`, ids.NewV7(), account.Id.String())
	api.execTenant(`INSERT INTO balances (account_id, asset_code, balance_key, tenant_id, posted, version) VALUES ($1, 'BRL', 'default', current_setting('kumi.tenant_id')::uuid, -5, 1)`, account.Id.String())

	api.expectProblem(api.updateStatus(account.Id, ledgerrest.AccountStatusClosed), http.StatusUnprocessableEntity, domain.ErrAccountHasPendingBalanceOrHolds)
	var fetched ledgerrest.Account
	api.expect(api.send(http.MethodGet, "/ledger/v1/accounts/"+account.Id.String(), nil), http.StatusOK, &fetched)
	if fetched.Status != ledgerrest.AccountStatusActive || fetched.Version != 1 {
		t.Fatalf("account changed: %+v", fetched)
	}
	if events := api.listOutbox(account.Id.String()); len(events) != 1 {
		t.Fatalf("events = %+v", events)
	}
}

func TestOverdraftLimitIsSetPerBalanceKey(t *testing.T) {
	api := newCatalogAPI(t)
	api.ensureAsset("BRL")
	ledger := api.createLedger(ids.NewV7().String())
	allow := true
	overdraft := api.createAccount(ledgerrest.CreateAccountRequest{LedgerId: ledger.Id, Alias: "@overdraft", Name: "Overdraft", AllowOverdraft: &allow})
	plain := api.createAccount(ledgerrest.CreateAccountRequest{LedgerId: ledger.Id, Alias: "@plain", Name: "Plain"})
	path := "/ledger/v1/accounts/" + overdraft.Id.String() + "/balances/BRL"

	var balance ledgerrest.Balance
	api.expect(api.send(http.MethodPut, path, `{"overdraft_limit":"50000"}`), http.StatusOK, &balance)
	if balance.OverdraftLimit == nil || *balance.OverdraftLimit != "50000" || balance.BalanceKey != "default" || balance.Posted != "0" || balance.Available != "0" {
		t.Fatalf("balance = %+v", balance)
	}
	var unlimited ledgerrest.Balance
	api.expect(api.send(http.MethodPut, path, `{}`), http.StatusOK, &unlimited)
	if unlimited.OverdraftLimit != nil {
		t.Fatalf("limit should be removed: %+v", unlimited)
	}
	var savings ledgerrest.Balance
	api.expect(api.send(http.MethodPut, path+"?balance_key=savings", `{"overdraft_limit":"0"}`), http.StatusOK, &savings)
	if savings.BalanceKey != "savings" || savings.OverdraftLimit == nil || *savings.OverdraftLimit != "0" {
		t.Fatalf("savings = %+v", savings)
	}

	problem := api.expectProblem(api.send(http.MethodPut, "/ledger/v1/accounts/"+plain.Id.String()+"/balances/BRL", `{"overdraft_limit":"1"}`), http.StatusBadRequest, errs.ValidationFailed)
	if len(problem.Errors) != 1 || problem.Errors[0].Field != "overdraft_limit" {
		t.Fatalf("problem = %+v", problem)
	}
	api.expect(api.send(http.MethodPut, "/ledger/v1/accounts/"+plain.Id.String()+"/balances/BRL", `{}`), http.StatusOK, nil)
	api.expectProblem(api.send(http.MethodPut, path, `{"overdraft_limit":"-1"}`), http.StatusBadRequest, errs.ValidationFailed)
	api.expectProblem(api.send(http.MethodPut, path, `{"overdraft_limit":"99999999999999999999"}`), http.StatusBadRequest, errs.ValidationFailed)
	api.expectProblem(api.send(http.MethodPut, path+"?balance_key=Bad!", `{}`), http.StatusBadRequest, errs.ValidationFailed)
	api.expectProblem(api.send(http.MethodPut, "/ledger/v1/accounts/"+overdraft.Id.String()+"/balances/XAU", `{}`), http.StatusUnprocessableEntity, domain.ErrUnknownAsset)
	api.expectProblem(api.send(http.MethodPut, "/ledger/v1/accounts/"+ids.NewV7().String()+"/balances/BRL", `{}`), http.StatusNotFound, errs.NotFound)

	api.expect(api.updateStatus(plain.Id, ledgerrest.AccountStatusClosed), http.StatusOK, nil)
	api.expectProblem(api.send(http.MethodPut, "/ledger/v1/accounts/"+plain.Id.String()+"/balances/BRL", `{}`), http.StatusUnprocessableEntity, domain.ErrAccountClosed)
}
