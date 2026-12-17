//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	ledgerrest "github.com/kumi-blocks/kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"

	"github.com/kumi-blocks/kura/internal/catalog/catalogapi"
	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

type routeAPI struct {
	*catalogAPI
	ledger ledgerrest.Ledger
}

func newRouteAPI(t *testing.T) *routeAPI {
	t.Helper()
	api := newCatalogAPI(t)
	pool, err := pgxpool.New(context.Background(), shared.appURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	db := postgres.NewDB(pool, postgres.WithSchemaSuffixes("ledger", "catalog"))
	logger := slog.New(slog.DiscardHandler)
	api.router = httpkit.NewRouter(logger, newAuthentication(t, sharedTenants.Resolver, logger), &bootstrap.APIServer{
		CatalogRoutes:     bootstrap.NewCatalogRoutes(db, logger),
		TransactionRoutes: bootstrap.NewTransactionRoutes(db, logger),
	})
	api.ensureAsset("BRL")
	return &routeAPI{catalogAPI: api, ledger: api.createLedger("routes-" + ids.NewV7().String())}
}

func (a *routeAPI) openAccount(allowOverdraft bool) ledgerrest.Id {
	a.t.Helper()
	alias := "@" + ids.NewV7().String()
	return a.createAccount(ledgerrest.CreateAccountRequest{LedgerId: a.ledger.Id, Alias: alias, Name: alias, AllowOverdraft: &allowOverdraft}).Id
}

func (a *routeAPI) routesPath(suffix string) string {
	return "/ledger/v1/ledgers/" + a.ledger.Id.String() + "/routes" + suffix
}

func (a *routeAPI) postTransaction(key string, body ledgerrest.CreateTransactionRequest) catalogResponse {
	a.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		a.t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/ledger/v1/transactions", bytes.NewReader(raw))
	req.Header.Set("Idempotency-Key", key)
	setToken(req, a.tenant)
	rec := httptest.NewRecorder()
	a.router.ServeHTTP(rec, req)
	return catalogResponse{status: rec.Code, body: rec.Body.Bytes(), headers: rec.Header()}
}

func (a *routeAPI) queryTenant(dst any, sql string, args ...any) {
	a.t.Helper()
	tx := beginScoped(a.t, connect(a.t, shared.appURL), tenantSchemaA, a.tenant.ID.String())
	defer func() { _ = tx.Rollback(context.Background()) }()
	if err := tx.QueryRow(context.Background(), sql, args...).Scan(dst); err != nil {
		a.t.Fatal(err)
	}
}

func ptr[T any](value T) *T {
	return &value
}

func paramLeg(name string, direction ledgerrest.Direction, amount ledgerrest.RouteAmount) ledgerrest.RouteLeg {
	return ledgerrest.RouteLeg{Name: name, AccountParam: &name, Direction: direction, Asset: "BRL", Amount: amount}
}

func fixedLeg(name string, account ledgerrest.Id, amount ledgerrest.RouteAmount) ledgerrest.RouteLeg {
	return ledgerrest.RouteLeg{Name: name, AccountId: &account, Direction: "credit", Asset: "BRL", Amount: amount}
}

var callAmount = ledgerrest.RouteAmount{Source: ledgerrest.RouteAmountSourceAmount}

func shareOf(basisPoints int32) ledgerrest.RouteAmount {
	return ledgerrest.RouteAmount{Source: ledgerrest.RouteAmountSourceShare, BasisPoints: &basisPoints}
}

func fixedAmount(value string) ledgerrest.RouteAmount {
	return ledgerrest.RouteAmount{Source: ledgerrest.RouteAmountSourceFixed, Value: &value}
}

func TestRoutesAreVersionedDeactivatedAndPublished(t *testing.T) {
	api := newRouteAPI(t)
	bank := api.openAccount(false)
	legs := []ledgerrest.RouteLeg{paramLeg("payer", "debit", callAmount), fixedLeg("bank", bank, callAmount)}

	var created ledgerrest.Route
	api.expect(api.send(http.MethodPost, api.routesPath(""), ledgerrest.CreateRouteRequest{Code: "pix.out", Legs: legs}), http.StatusCreated, &created)
	if created.Version != 1 || created.Status != ledgerrest.RouteStatusActive || len(created.Legs) != 2 || *created.Legs[0].BalanceKey != "default" {
		t.Fatalf("created = %+v", created)
	}
	api.expectProblem(api.send(http.MethodPost, api.routesPath(""), ledgerrest.CreateRouteRequest{Code: "pix.out", Legs: legs}), http.StatusConflict, errs.Conflict)

	description := "second"
	var updated ledgerrest.Route
	api.expect(api.send(http.MethodPut, api.routesPath("/pix.out"), ledgerrest.UpdateRouteRequest{Description: &description, Legs: legs}), http.StatusOK, &updated)
	if updated.Version != 2 || updated.Id == created.Id || *updated.Description != "second" {
		t.Fatalf("updated = %+v", updated)
	}

	api.assertRouteVersions()

	var inactive, again ledgerrest.Route
	api.expect(api.send(http.MethodDelete, api.routesPath("/pix.out"), nil), http.StatusOK, &inactive)
	api.expect(api.send(http.MethodDelete, api.routesPath("/pix.out"), nil), http.StatusOK, &again)
	if inactive.Version != 3 || inactive.Status != ledgerrest.RouteStatusInactive || again.Id != inactive.Id {
		t.Fatalf("inactive = %+v, again = %+v", inactive, again)
	}

	api.assertRouteEvents("pix.out", "kura.route.created.v1", "kura.route.updated.v1", "kura.route.deactivated.v1")
}

func (a *routeAPI) assertRouteVersions() {
	a.t.Helper()
	var latest, first ledgerrest.Route
	a.expect(a.send(http.MethodGet, a.routesPath("/pix.out"), nil), http.StatusOK, &latest)
	a.expect(a.send(http.MethodGet, a.routesPath("/pix.out/versions/1"), nil), http.StatusOK, &first)
	if latest.Version != 2 || first.Version != 1 || first.Description != nil {
		a.t.Fatalf("latest v%d, first v%d", latest.Version, first.Version)
	}
	a.expectProblem(a.send(http.MethodGet, a.routesPath("/pix.out?min_version=3"), nil), http.StatusConflict, errs.Conflict)
	a.expectProblem(a.send(http.MethodGet, a.routesPath("/pix.out/versions/9"), nil), http.StatusNotFound, errs.NotFound)
}

func (a *routeAPI) assertRouteEvents(code string, wantTypes ...string) {
	a.t.Helper()
	events := a.listOutbox(a.ledger.Id.String() + "/" + code)
	if len(events) != len(wantTypes) {
		a.t.Fatalf("events = %d", len(events))
	}
	for i, event := range events {
		if event.eventType != wantTypes[i] || event.topic != "kura.route.v1" || event.version != int64(i+1) {
			a.t.Fatalf("event %d = %s %s v%d", i, event.eventType, event.topic, event.version)
		}
	}
}

func TestRoutesAreListedAtTheirLatestVersion(t *testing.T) {
	api := newRouteAPI(t)
	legs := []ledgerrest.RouteLeg{paramLeg("payer", "debit", callAmount), paramLeg("payee", "credit", callAmount)}
	for _, code := range []string{"b.route", "a.route", "c.route"} {
		api.expect(api.send(http.MethodPost, api.routesPath(""), ledgerrest.CreateRouteRequest{Code: code, Legs: legs}), http.StatusCreated, nil)
	}
	api.expect(api.send(http.MethodPut, api.routesPath("/b.route"), ledgerrest.UpdateRouteRequest{Legs: legs}), http.StatusOK, nil)

	var first, second ledgerrest.RouteList
	api.expect(api.send(http.MethodGet, api.routesPath("?limit=2"), nil), http.StatusOK, &first)
	if len(first.Data) != 2 || first.Data[0].Code != "a.route" || first.Data[1].Code != "b.route" || first.Data[1].Version != 2 || !first.Page.HasMore {
		t.Fatalf("first page = %+v", first)
	}
	api.expect(api.send(http.MethodGet, api.routesPath("?limit=2&cursor="+*first.Page.NextCursor), nil), http.StatusOK, &second)
	if len(second.Data) != 1 || second.Data[0].Code != "c.route" || second.Page.HasMore {
		t.Fatalf("second page = %+v", second)
	}
}

func TestRoutesRefuseInvalidTemplates(t *testing.T) {
	api := newRouteAPI(t)
	bank := api.openAccount(false)
	unknownAccount := ledgerrest.Id(ids.NewV7())
	api.ensureAsset("PTS")
	usd := paramLeg("payee", "credit", callAmount)
	usd.Asset = "ZZZ"
	points := paramLeg("payee", "credit", callAmount)
	points.Asset = "PTS"
	cases := []struct {
		name   string
		path   string
		legs   []ledgerrest.RouteLeg
		status int
		code   errs.Definition
	}{
		{"unbalanced shares", api.routesPath(""), []ledgerrest.RouteLeg{paramLeg("payer", "debit", callAmount), paramLeg("payee", "credit", shareOf(9000))}, http.StatusUnprocessableEntity, catalogapi.ErrUnbalancedRoute},
		{"unbalanced fixed", api.routesPath(""), []ledgerrest.RouteLeg{paramLeg("payer", "debit", fixedAmount("10")), fixedLeg("bank", bank, fixedAmount("11"))}, http.StatusUnprocessableEntity, catalogapi.ErrUnbalancedRoute},
		{"balanced only across assets", api.routesPath(""), []ledgerrest.RouteLeg{paramLeg("payer", "debit", callAmount), points}, http.StatusUnprocessableEntity, catalogapi.ErrUnbalancedRoute},
		{"unknown account", api.routesPath(""), []ledgerrest.RouteLeg{paramLeg("payer", "debit", callAmount), fixedLeg("bank", unknownAccount, callAmount)}, http.StatusUnprocessableEntity, catalogapi.ErrUnknownAccount},
		{"unknown asset", api.routesPath(""), []ledgerrest.RouteLeg{func() ledgerrest.RouteLeg { l := paramLeg("payer", "debit", callAmount); l.Asset = "ZZZ"; return l }(), usd}, http.StatusUnprocessableEntity, catalogapi.ErrUnknownAsset},
		{"unknown ledger", "/ledger/v1/ledgers/" + ids.NewV7().String() + "/routes", []ledgerrest.RouteLeg{paramLeg("payer", "debit", callAmount), paramLeg("payee", "credit", callAmount)}, http.StatusUnprocessableEntity, catalogapi.ErrUnknownLedger},
		{"account and parameter", api.routesPath(""), []ledgerrest.RouteLeg{paramLeg("payer", "debit", callAmount), func() ledgerrest.RouteLeg {
			l := fixedLeg("bank", bank, callAmount)
			p := "bank"
			l.AccountParam = &p
			return l
		}()}, http.StatusBadRequest, errs.ValidationFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(_ *testing.T) {
			api.expectProblem(api.send(http.MethodPost, tc.path, ledgerrest.CreateRouteRequest{Code: "bad.route", Legs: tc.legs}), tc.status, tc.code)
		})
	}
	api.expectProblem(api.send(http.MethodPut, api.routesPath("/missing"), ledgerrest.UpdateRouteRequest{Legs: []ledgerrest.RouteLeg{paramLeg("payer", "debit", callAmount), paramLeg("payee", "credit", callAmount)}}), http.StatusNotFound, errs.NotFound)
	api.expectProblem(api.send(http.MethodDelete, api.routesPath("/missing"), nil), http.StatusNotFound, errs.NotFound)
	api.expectProblem(api.send(http.MethodGet, api.routesPath("/Bad%20Code"), nil), http.StatusBadRequest, errs.ValidationFailed)
}

func TestPostingByRouteEqualsTheManualPosting(t *testing.T) {
	api := newRouteAPI(t)
	fee := api.openAccount(false)
	legs := []ledgerrest.RouteLeg{
		paramLeg("payer", "debit", callAmount),
		paramLeg("merchant", "credit", shareOf(9750)),
		fixedLeg("fee", fee, shareOf(250)),
		paramLeg("payer_fixed", "debit", fixedAmount("30")),
		paramLeg("merchant_fixed", "credit", fixedAmount("30")),
	}
	legs[3].AccountParam, legs[4].AccountParam = ptr("payer"), ptr("merchant")
	api.expect(api.send(http.MethodPost, api.routesPath(""), ledgerrest.CreateRouteRequest{Code: "card.sale", Legs: legs}), http.StatusCreated, nil)

	payerA, merchantA := api.openAccount(true), api.openAccount(false)
	payerB, merchantB := api.openAccount(true), api.openAccount(false)
	amount := "12345"
	var byRoute ledgerrest.Transaction
	api.expect(api.postTransaction(ids.NewV7().String(), ledgerrest.CreateTransactionRequest{
		LedgerId: api.ledger.Id, RouteCode: ptr("card.sale"), Amount: &amount,
		Accounts: &map[string]ledgerrest.Id{"payer": payerA, "merchant": merchantA},
	}), http.StatusCreated, &byRoute)
	manualLegs := []ledgerrest.Leg{
		{AccountId: payerB, Direction: "debit", Amount: "12345", Asset: "BRL"},
		{AccountId: merchantB, Direction: "credit", Amount: "12036", Asset: "BRL"},
		{AccountId: fee, Direction: "credit", Amount: "309", Asset: "BRL"},
		{AccountId: payerB, Direction: "debit", Amount: "30", Asset: "BRL"},
		{AccountId: merchantB, Direction: "credit", Amount: "30", Asset: "BRL"},
	}
	var manual ledgerrest.Transaction
	api.expect(api.postTransaction(ids.NewV7().String(), ledgerrest.CreateTransactionRequest{LedgerId: api.ledger.Id, Legs: &manualLegs}), http.StatusCreated, &manual)

	if byRoute.RouteCode == nil || *byRoute.RouteCode != "card.sale" || byRoute.RouteVersion == nil || *byRoute.RouteVersion != 1 || manual.RouteVersion != nil {
		t.Fatalf("route fields: %v %v", byRoute.RouteCode, byRoute.RouteVersion)
	}
	compareTwinEntries(t, byRoute, manual, map[ledgerrest.Id]ledgerrest.Id{payerA: payerB, merchantA: merchantB, fee: fee}, fee)
	var stored int64
	api.queryTenant(&stored, `SELECT route_version FROM transactions WHERE id = $1`, byRoute.Id)
	if stored != 1 {
		t.Fatalf("stored route_version = %d", stored)
	}
}

func compareTwinEntries(t *testing.T, byRoute, manual ledgerrest.Transaction, twin map[ledgerrest.Id]ledgerrest.Id, shared ledgerrest.Id) {
	t.Helper()
	if len(byRoute.Entries) != len(manual.Entries) {
		t.Fatalf("entries %d vs %d", len(byRoute.Entries), len(manual.Entries))
	}
	for i, entry := range byRoute.Entries {
		other := manual.Entries[i]
		sameLeg := twin[entry.AccountId] == other.AccountId && entry.Direction == other.Direction && entry.Amount == other.Amount && entry.Kind == other.Kind
		sameBalance := entry.AccountId == shared || (*entry.BalanceBefore == *other.BalanceBefore && *entry.BalanceAfter == *other.BalanceAfter && *entry.Version == *other.Version)
		if !sameLeg || !sameBalance {
			t.Fatalf("entry %d: %+v vs %+v", i, entry, other)
		}
	}
}

func TestPostingByRouteFollowsVersionsAndRefusals(t *testing.T) {
	api := newRouteAPI(t)
	oldBank, newBank := api.openAccount(false), api.openAccount(false)
	payer := api.openAccount(true)
	api.expect(api.send(http.MethodPost, api.routesPath(""), ledgerrest.CreateRouteRequest{Code: "pix.out", Legs: []ledgerrest.RouteLeg{paramLeg("payer", "debit", callAmount), fixedLeg("bank", oldBank, callAmount)}}), http.StatusCreated, nil)
	api.expect(api.send(http.MethodPut, api.routesPath("/pix.out"), ledgerrest.UpdateRouteRequest{Legs: []ledgerrest.RouteLeg{paramLeg("payer", "debit", callAmount), fixedLeg("bank", newBank, callAmount)}}), http.StatusOK, nil)

	call := func(version *int64, accounts map[string]ledgerrest.Id, code string) catalogResponse {
		amount := "100"
		return api.postTransaction(ids.NewV7().String(), ledgerrest.CreateTransactionRequest{LedgerId: api.ledger.Id, RouteCode: &code, RouteVersion: version, Amount: &amount, Accounts: &accounts})
	}
	payerOnly := map[string]ledgerrest.Id{"payer": payer}
	var latest, pinned ledgerrest.Transaction
	api.expect(call(nil, payerOnly, "pix.out"), http.StatusCreated, &latest)
	api.expect(call(ptr(int64(1)), payerOnly, "pix.out"), http.StatusCreated, &pinned)
	if *latest.RouteVersion != 2 || latest.Entries[1].AccountId != newBank || *pinned.RouteVersion != 1 || pinned.Entries[1].AccountId != oldBank {
		t.Fatalf("latest v%d %s, pinned v%d %s", *latest.RouteVersion, latest.Entries[1].AccountId, *pinned.RouteVersion, pinned.Entries[1].AccountId)
	}

	api.expectProblem(call(nil, map[string]ledgerrest.Id{}, "pix.out"), http.StatusUnprocessableEntity, catalogapi.ErrRouteMismatch)
	api.expectProblem(call(nil, map[string]ledgerrest.Id{"payer": payer, "other": payer}, "pix.out"), http.StatusUnprocessableEntity, catalogapi.ErrRouteMismatch)
	api.expectProblem(call(nil, payerOnly, "missing"), http.StatusUnprocessableEntity, catalogapi.ErrUnknownRoute)
	api.expectProblem(call(ptr(int64(7)), payerOnly, "pix.out"), http.StatusUnprocessableEntity, catalogapi.ErrUnknownRoute)
	api.expect(api.send(http.MethodDelete, api.routesPath("/pix.out"), nil), http.StatusOK, nil)
	api.expectProblem(call(nil, payerOnly, "pix.out"), http.StatusUnprocessableEntity, catalogapi.ErrRouteInactive)
	api.expectProblem(call(ptr(int64(1)), payerOnly, "pix.out"), http.StatusUnprocessableEntity, catalogapi.ErrRouteInactive)
}
