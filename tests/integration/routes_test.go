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

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"

	"github.com/kumi-blocks/kura/internal/catalog/catalogapi"
	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

type routeAPI struct {
	*catalogAPI
	ledger apitypes.Ledger
}

func newRouteAPI(t *testing.T) *routeAPI {
	t.Helper()
	return newRouteAPIWithLicense(t, activeLicense{})
}

func newRouteAPIWithLicense(t *testing.T, gate httpkit.LicenseGate) *routeAPI {
	t.Helper()
	api := newCatalogAPI(t)
	pool, err := pgxpool.New(context.Background(), shared.appURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	db := postgres.NewDB(pool, postgres.WithSchemaSuffixes("ledger", "catalog"))
	logger := slog.New(slog.DiscardHandler)
	api.router = newRouter(t, sharedTenants.Resolver,
		bootstrap.NewCatalogRoutes(db, gate, logger),
		bootstrap.NewTransactionRoutes(db, logger),
	)
	api.ensureAsset("BRL")
	return &routeAPI{catalogAPI: api, ledger: api.createLedger("routes-" + ids.NewV7().String())}
}

func (a *routeAPI) openAccount(allowOverdraft bool) apitypes.Id {
	a.t.Helper()
	alias := "@" + ids.NewV7().String()
	return a.createAccount(apitypes.CreateAccountRequest{LedgerId: a.ledger.Id, Alias: alias, Name: alias, AllowOverdraft: &allowOverdraft}).Id
}

func (a *routeAPI) routesPath(suffix string) string {
	return "/kura/v1/ledgers/" + a.ledger.Id.String() + "/routes" + suffix
}

func (a *routeAPI) postTransaction(key string, body apitypes.CreateTransactionRequest) catalogResponse {
	a.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		a.t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/kura/v1/transactions", bytes.NewReader(raw))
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

func paramLeg(name string, direction apitypes.Direction, amount apitypes.RouteAmount) apitypes.RouteLeg {
	return apitypes.RouteLeg{Name: name, AccountParam: &name, Direction: direction, Asset: "BRL", Amount: amount}
}

func fixedLeg(name string, account apitypes.Id, amount apitypes.RouteAmount) apitypes.RouteLeg {
	return apitypes.RouteLeg{Name: name, AccountId: &account, Direction: "credit", Asset: "BRL", Amount: amount}
}

var callAmount = apitypes.RouteAmount{Source: apitypes.RouteAmountSourceAmount}

func shareOf(basisPoints int32) apitypes.RouteAmount {
	return apitypes.RouteAmount{Source: apitypes.RouteAmountSourceShare, BasisPoints: &basisPoints}
}

func fixedAmount(value string) apitypes.RouteAmount {
	return apitypes.RouteAmount{Source: apitypes.RouteAmountSourceFixed, Value: &value}
}

func TestRoutesAreVersionedDeactivatedAndPublished(t *testing.T) {
	api := newRouteAPI(t)
	bank := api.openAccount(false)
	legs := []apitypes.RouteLeg{paramLeg("payer", "debit", callAmount), fixedLeg("bank", bank, callAmount)}

	var created apitypes.Route
	api.expect(api.send(http.MethodPost, api.routesPath(""), apitypes.CreateRouteRequest{Code: "pix.out", Legs: legs}), http.StatusCreated, &created)
	if created.Version != 1 || created.Status != apitypes.RouteStatusActive || len(created.Legs) != 2 || *created.Legs[0].BalanceKey != "default" {
		t.Fatalf("created = %+v", created)
	}
	api.expectProblem(api.send(http.MethodPost, api.routesPath(""), apitypes.CreateRouteRequest{Code: "pix.out", Legs: legs}), http.StatusConflict, errs.Conflict)

	description := "second"
	var updated apitypes.Route
	api.expect(api.send(http.MethodPut, api.routesPath("/pix.out"), apitypes.UpdateRouteRequest{Description: &description, Legs: legs}), http.StatusOK, &updated)
	if updated.Version != 2 || updated.Id == created.Id || *updated.Description != "second" {
		t.Fatalf("updated = %+v", updated)
	}

	api.assertRouteVersions()

	var inactive, again apitypes.Route
	api.expect(api.send(http.MethodDelete, api.routesPath("/pix.out"), nil), http.StatusOK, &inactive)
	api.expect(api.send(http.MethodDelete, api.routesPath("/pix.out"), nil), http.StatusOK, &again)
	if inactive.Version != 3 || inactive.Status != apitypes.RouteStatusInactive || again.Id != inactive.Id {
		t.Fatalf("inactive = %+v, again = %+v", inactive, again)
	}

	api.assertRouteEvents("pix.out", "kura.route.created.v1", "kura.route.updated.v1", "kura.route.deactivated.v1")
}

func (a *routeAPI) assertRouteVersions() {
	a.t.Helper()
	var latest, first apitypes.Route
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
	legs := []apitypes.RouteLeg{paramLeg("payer", "debit", callAmount), paramLeg("payee", "credit", callAmount)}
	for _, code := range []string{"b.route", "a.route", "c.route"} {
		api.expect(api.send(http.MethodPost, api.routesPath(""), apitypes.CreateRouteRequest{Code: code, Legs: legs}), http.StatusCreated, nil)
	}
	api.expect(api.send(http.MethodPut, api.routesPath("/b.route"), apitypes.UpdateRouteRequest{Legs: legs}), http.StatusOK, nil)

	var first, second apitypes.RouteList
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
	unknownAccount := apitypes.Id(ids.NewV7())
	api.ensureAsset("PTS")
	usd := paramLeg("payee", "credit", callAmount)
	usd.Asset = "ZZZ"
	points := paramLeg("payee", "credit", callAmount)
	points.Asset = "PTS"
	cases := []struct {
		name   string
		path   string
		legs   []apitypes.RouteLeg
		status int
		code   errs.Definition
	}{
		{"unbalanced shares", api.routesPath(""), []apitypes.RouteLeg{paramLeg("payer", "debit", callAmount), paramLeg("payee", "credit", shareOf(9000))}, http.StatusUnprocessableEntity, catalogapi.ErrUnbalancedRoute},
		{"unbalanced fixed", api.routesPath(""), []apitypes.RouteLeg{paramLeg("payer", "debit", fixedAmount("10")), fixedLeg("bank", bank, fixedAmount("11"))}, http.StatusUnprocessableEntity, catalogapi.ErrUnbalancedRoute},
		{"balanced only across assets", api.routesPath(""), []apitypes.RouteLeg{paramLeg("payer", "debit", callAmount), points}, http.StatusUnprocessableEntity, catalogapi.ErrUnbalancedRoute},
		{"unknown account", api.routesPath(""), []apitypes.RouteLeg{paramLeg("payer", "debit", callAmount), fixedLeg("bank", unknownAccount, callAmount)}, http.StatusUnprocessableEntity, catalogapi.ErrUnknownAccount},
		{"unknown asset", api.routesPath(""), []apitypes.RouteLeg{func() apitypes.RouteLeg { l := paramLeg("payer", "debit", callAmount); l.Asset = "ZZZ"; return l }(), usd}, http.StatusUnprocessableEntity, catalogapi.ErrUnknownAsset},
		{"unknown ledger", "/kura/v1/ledgers/" + ids.NewV7().String() + "/routes", []apitypes.RouteLeg{paramLeg("payer", "debit", callAmount), paramLeg("payee", "credit", callAmount)}, http.StatusUnprocessableEntity, catalogapi.ErrUnknownLedger},
		{"account and parameter", api.routesPath(""), []apitypes.RouteLeg{paramLeg("payer", "debit", callAmount), func() apitypes.RouteLeg {
			l := fixedLeg("bank", bank, callAmount)
			p := "bank"
			l.AccountParam = &p
			return l
		}()}, http.StatusBadRequest, errs.ValidationFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(_ *testing.T) {
			api.expectProblem(api.send(http.MethodPost, tc.path, apitypes.CreateRouteRequest{Code: "bad.route", Legs: tc.legs}), tc.status, tc.code)
		})
	}
	api.expectProblem(api.send(http.MethodPut, api.routesPath("/missing"), apitypes.UpdateRouteRequest{Legs: []apitypes.RouteLeg{paramLeg("payer", "debit", callAmount), paramLeg("payee", "credit", callAmount)}}), http.StatusNotFound, errs.NotFound)
	api.expectProblem(api.send(http.MethodDelete, api.routesPath("/missing"), nil), http.StatusNotFound, errs.NotFound)
	api.expectProblem(api.send(http.MethodGet, api.routesPath("/Bad%20Code"), nil), http.StatusBadRequest, errs.ValidationFailed)
}

func TestPostingByRouteEqualsTheManualPosting(t *testing.T) {
	api := newRouteAPI(t)
	fee := api.openAccount(false)
	legs := []apitypes.RouteLeg{
		paramLeg("payer", "debit", callAmount),
		paramLeg("merchant", "credit", shareOf(9750)),
		fixedLeg("fee", fee, shareOf(250)),
		paramLeg("payer_fixed", "debit", fixedAmount("30")),
		paramLeg("merchant_fixed", "credit", fixedAmount("30")),
	}
	legs[3].AccountParam, legs[4].AccountParam = ptr("payer"), ptr("merchant")
	api.expect(api.send(http.MethodPost, api.routesPath(""), apitypes.CreateRouteRequest{Code: "card.sale", Legs: legs}), http.StatusCreated, nil)

	payerA, merchantA := api.openAccount(true), api.openAccount(false)
	payerB, merchantB := api.openAccount(true), api.openAccount(false)
	amount := "12345"
	var byRoute apitypes.Transaction
	api.expect(api.postTransaction(ids.NewV7().String(), apitypes.CreateTransactionRequest{
		LedgerId: api.ledger.Id, RouteCode: ptr("card.sale"), Amount: &amount,
		Accounts: &apitypes.AccountsByParam{"payer": payerA, "merchant": merchantA},
	}), http.StatusCreated, &byRoute)
	manualLegs := []apitypes.Leg{
		{AccountId: payerB, Direction: "debit", Amount: "12345", Asset: "BRL"},
		{AccountId: merchantB, Direction: "credit", Amount: "12036", Asset: "BRL"},
		{AccountId: fee, Direction: "credit", Amount: "309", Asset: "BRL"},
		{AccountId: payerB, Direction: "debit", Amount: "30", Asset: "BRL"},
		{AccountId: merchantB, Direction: "credit", Amount: "30", Asset: "BRL"},
	}
	var manual apitypes.Transaction
	api.expect(api.postTransaction(ids.NewV7().String(), apitypes.CreateTransactionRequest{LedgerId: api.ledger.Id, Legs: &manualLegs}), http.StatusCreated, &manual)

	if byRoute.RouteCode == nil || *byRoute.RouteCode != "card.sale" || byRoute.RouteVersion == nil || *byRoute.RouteVersion != 1 || manual.RouteVersion != nil {
		t.Fatalf("route fields: %v %v", byRoute.RouteCode, byRoute.RouteVersion)
	}
	compareTwinEntries(t, byRoute, manual, map[apitypes.Id]apitypes.Id{payerA: payerB, merchantA: merchantB, fee: fee}, fee)
	var stored int64
	api.queryTenant(&stored, `SELECT route_version FROM transactions WHERE id = $1`, byRoute.Id)
	if stored != 1 {
		t.Fatalf("stored route_version = %d", stored)
	}
}

func compareTwinEntries(t *testing.T, byRoute, manual apitypes.Transaction, twin map[apitypes.Id]apitypes.Id, shared apitypes.Id) {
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
	api.expect(api.send(http.MethodPost, api.routesPath(""), apitypes.CreateRouteRequest{Code: "pix.out", Legs: []apitypes.RouteLeg{paramLeg("payer", "debit", callAmount), fixedLeg("bank", oldBank, callAmount)}}), http.StatusCreated, nil)
	api.expect(api.send(http.MethodPut, api.routesPath("/pix.out"), apitypes.UpdateRouteRequest{Legs: []apitypes.RouteLeg{paramLeg("payer", "debit", callAmount), fixedLeg("bank", newBank, callAmount)}}), http.StatusOK, nil)

	call := func(version *int64, accounts apitypes.AccountsByParam, code string) catalogResponse {
		amount := "100"
		return api.postTransaction(ids.NewV7().String(), apitypes.CreateTransactionRequest{LedgerId: api.ledger.Id, RouteCode: &code, RouteVersion: version, Amount: &amount, Accounts: &accounts})
	}
	payerOnly := apitypes.AccountsByParam{"payer": payer}
	var latest, pinned apitypes.Transaction
	api.expect(call(nil, payerOnly, "pix.out"), http.StatusCreated, &latest)
	api.expect(call(ptr(int64(1)), payerOnly, "pix.out"), http.StatusCreated, &pinned)
	if *latest.RouteVersion != 2 || latest.Entries[1].AccountId != newBank || *pinned.RouteVersion != 1 || pinned.Entries[1].AccountId != oldBank {
		t.Fatalf("latest v%d %s, pinned v%d %s", *latest.RouteVersion, latest.Entries[1].AccountId, *pinned.RouteVersion, pinned.Entries[1].AccountId)
	}

	api.expectProblem(call(nil, apitypes.AccountsByParam{}, "pix.out"), http.StatusUnprocessableEntity, catalogapi.ErrRouteMismatch)
	api.expectProblem(call(nil, apitypes.AccountsByParam{"payer": payer, "other": payer}, "pix.out"), http.StatusUnprocessableEntity, catalogapi.ErrRouteMismatch)
	api.expectProblem(call(nil, payerOnly, "missing"), http.StatusUnprocessableEntity, catalogapi.ErrUnknownRoute)
	api.expectProblem(call(ptr(int64(7)), payerOnly, "pix.out"), http.StatusUnprocessableEntity, catalogapi.ErrUnknownRoute)
	api.expect(api.send(http.MethodDelete, api.routesPath("/pix.out"), nil), http.StatusOK, nil)
	api.expectProblem(call(nil, payerOnly, "pix.out"), http.StatusUnprocessableEntity, catalogapi.ErrRouteInactive)
	api.expectProblem(call(ptr(int64(1)), payerOnly, "pix.out"), http.StatusUnprocessableEntity, catalogapi.ErrRouteInactive)
}
