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
	ledgerpg "github.com/kumi-blocks/kura/internal/ledger/adapters/postgres"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
)

type holdRouteAPI struct {
	*routeAPI
	payer, settlement, revenue apitypes.Id
}

func newHoldRouteAPI(t *testing.T) *holdRouteAPI {
	t.Helper()
	api := newRouteAPI(t)
	pool, err := pgxpool.New(context.Background(), shared.appURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	db := postgres.NewDB(pool, postgres.WithSchemaSuffixes("ledger", "catalog"))
	logger := slog.New(slog.DiscardHandler)
	api.router = newRouter(t, sharedTenants.Resolver,
		bootstrap.NewCatalogRoutes(db, activeLicense{}, logger),
		bootstrap.NewTransactionRoutes(db, logger),
		bootstrap.NewHoldRoutes(db, logger),
	)
	h := &holdRouteAPI{routeAPI: api, payer: api.openAccount(false), settlement: api.openAccount(false), revenue: api.openAccount(false)}
	funding := api.openAccount(true)
	legs := []apitypes.Leg{
		{AccountId: funding, Direction: "debit", Amount: "1000", Asset: "BRL"},
		{AccountId: h.payer, Direction: "credit", Amount: "1000", Asset: "BRL"},
	}
	api.expect(api.postTransaction(ids.NewV7().String(), apitypes.CreateTransactionRequest{LedgerId: api.ledger.Id, Legs: &legs}), http.StatusCreated, nil)
	return h
}

func (h *holdRouteAPI) sendWithKey(path, key string, body any) catalogResponse {
	h.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		h.t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.Header.Set("Idempotency-Key", key)
	setToken(req, h.tenant)
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return catalogResponse{status: rec.Code, body: rec.Body.Bytes(), headers: rec.Header()}
}

func (h *holdRouteAPI) placeHold() apitypes.Hold {
	h.t.Helper()
	var hold apitypes.Hold
	request := apitypes.CreateHoldRequest{LedgerId: h.ledger.Id, AccountId: h.payer, Amount: "300", Asset: "BRL"}
	h.expect(h.sendWithKey("/kura/v1/holds", ids.NewV7().String(), request), http.StatusCreated, &hold)
	return hold
}

func (h *holdRouteAPI) commitByRoute(holdID apitypes.Id, key, code, amount string, accounts apitypes.AccountsByParam) catalogResponse {
	h.t.Helper()
	return h.sendWithKey("/kura/v1/holds/"+holdID.String()+"/commit", key, apitypes.CommitHoldRequest{RouteCode: &code, Amount: &amount, Accounts: &accounts})
}

func (h *holdRouteAPI) createRoute(code string, legs ...apitypes.RouteLeg) {
	h.t.Helper()
	h.expect(h.send(http.MethodPost, h.routesPath(""), apitypes.CreateRouteRequest{Code: code, Legs: legs}), http.StatusCreated, nil)
}

func (h *holdRouteAPI) readBalance(account apitypes.Id) (posted, onHold int64) {
	h.t.Helper()
	tx := beginScoped(h.t, connect(h.t, shared.appURL), tenantSchemaA, h.tenant.ID.String())
	defer func() { _ = tx.Rollback(context.Background()) }()
	err := tx.QueryRow(context.Background(), `SELECT COALESCE(sum(posted), 0), COALESCE(sum(on_hold), 0) FROM balances WHERE account_id = $1 AND asset_code = 'BRL' AND balance_key = 'default'`, account).
		Scan(&posted, &onHold)
	if err != nil {
		h.t.Fatal(err)
	}
	return posted, onHold
}

func (h *holdRouteAPI) expectBalance(account apitypes.Id, posted, onHold int64) {
	h.t.Helper()
	if gotPosted, gotOnHold := h.readBalance(account); gotPosted != posted || gotOnHold != onHold {
		h.t.Fatalf("account %s is %d posted, %d on hold; want %d, %d", account, gotPosted, gotOnHold, posted, onHold)
	}
}

func (h *holdRouteAPI) expectRouteCommit(hold apitypes.Hold, response catalogResponse, code, committed string) apitypes.CommitHoldResult {
	h.t.Helper()
	var result apitypes.CommitHoldResult
	h.expect(response, http.StatusOK, &result)
	if result.Hold.Status != apitypes.HoldStatusCommitted || result.Hold.CommittedAmount != committed || result.Hold.Version != 2 ||
		result.Hold.TransactionId == nil || *result.Hold.TransactionId != result.Transaction.Id {
		h.t.Fatalf("unexpected hold: %+v", result.Hold)
	}
	transaction := result.Transaction
	if transaction.Type != apitypes.HoldCommit || transaction.HoldId == nil || *transaction.HoldId != hold.Id ||
		transaction.RouteCode == nil || *transaction.RouteCode != code || transaction.RouteVersion == nil || *transaction.RouteVersion != 1 {
		h.t.Fatalf("unexpected transaction: %+v", transaction)
	}
	return result
}

func (h *holdRouteAPI) listEventTypes(aggregateID apitypes.Id) []string {
	h.t.Helper()
	rows := h.listOutbox(aggregateID.String())
	types := make([]string, 0, len(rows))
	for _, row := range rows {
		types = append(types, row.eventType)
	}
	return types
}

func TestCommitHoldByRouteTotalAndPartial(t *testing.T) {
	h := newHoldRouteAPI(t)
	h.createRoute("pix.capture", paramLeg("payer", "debit", callAmount), paramLeg("settlement", "credit", callAmount))
	settlementOnly := apitypes.AccountsByParam{"settlement": h.settlement}

	total := h.placeHold()
	result := h.expectRouteCommit(total, h.commitByRoute(total.Id, ids.NewV7().String(), "pix.capture", "300", settlementOnly), "pix.capture", "300")
	if entry := result.Transaction.Entries[0]; entry.AccountId != h.payer || entry.Amount != "300" || entry.Direction != "debit" {
		t.Fatalf("payer entry = %+v", entry)
	}
	h.expectBalance(h.payer, 700, 0)
	h.expectBalance(h.settlement, 300, 0)
	expectEvents(t, h.listEventTypes(total.Id), ledgerpg.HoldCreatedV1, ledgerpg.HoldCommittedV1)
	expectEvents(t, h.listEventTypes(result.Transaction.Id), ledgerpg.TransactionCreatedV1)

	partial := h.placeHold()
	key := ids.NewV7().String()
	explicit := apitypes.AccountsByParam{"payer": h.payer, "settlement": h.settlement}
	first := h.commitByRoute(partial.Id, key, "pix.capture", "120", explicit)
	h.expectRouteCommit(partial, first, "pix.capture", "120")
	h.expectBalance(h.payer, 580, 0)
	h.expectBalance(h.settlement, 420, 0)

	replay := h.commitByRoute(partial.Id, key, "pix.capture", "120", explicit)
	if replay.status != http.StatusOK || replay.headers.Get("Idempotent-Replayed") != "true" || !bytes.Equal(replay.body, first.body) {
		t.Fatalf("replay: %d %s", replay.status, replay.body)
	}
	h.expectProblem(h.commitByRoute(partial.Id, key, "pix.capture", "121", explicit), http.StatusUnprocessableEntity, errs.IdempotencyKeyReused)
	h.expectProblem(h.commitByRoute(partial.Id, ids.NewV7().String(), "pix.capture", "1", explicit), http.StatusConflict, domain.ErrHoldAlreadySettled)
}

func TestCommitHoldByRouteWithFeeLegs(t *testing.T) {
	h := newHoldRouteAPI(t)
	fee := fixedAmount("2")
	h.createRoute("pix.out",
		paramLeg("payer", "debit", callAmount),
		paramLeg("settlement", "credit", callAmount),
		apitypes.RouteLeg{Name: "fee", AccountParam: ptr("payer"), Direction: "debit", Asset: "BRL", Amount: fee},
		fixedLeg("revenue", h.revenue, fee),
	)
	settlementOnly := apitypes.AccountsByParam{"settlement": h.settlement}

	hold := h.placeHold()
	h.expectProblem(h.commitByRoute(hold.Id, ids.NewV7().String(), "pix.out", "299", settlementOnly), http.StatusUnprocessableEntity, domain.ErrCommitExceedsHold)
	h.expectBalance(h.payer, 1000, 300)
	h.expectRouteCommit(hold, h.commitByRoute(hold.Id, ids.NewV7().String(), "pix.out", "298", settlementOnly), "pix.out", "300")
	h.expectBalance(h.payer, 700, 0)
	h.expectBalance(h.settlement, 298, 0)
	h.expectBalance(h.revenue, 2, 0)

	sponsor := h.openAccount(true)
	sponsored := fixedAmount("5")
	h.createRoute("pix.sponsored",
		paramLeg("payer", "debit", callAmount),
		paramLeg("settlement", "credit", callAmount),
		apitypes.RouteLeg{Name: "fee", AccountParam: ptr("sponsor"), Direction: "debit", Asset: "BRL", Amount: sponsored},
		fixedLeg("revenue", h.revenue, sponsored),
	)
	second := h.placeHold()
	accounts := apitypes.AccountsByParam{"settlement": h.settlement, "sponsor": sponsor}
	h.expectRouteCommit(second, h.commitByRoute(second.Id, ids.NewV7().String(), "pix.sponsored", "300", accounts), "pix.sponsored", "300")
	h.expectBalance(h.payer, 400, 0)
	h.expectBalance(h.settlement, 598, 0)
	h.expectBalance(h.revenue, 7, 0)
	h.expectBalance(sponsor, -5, 0)
}

func TestCommitHoldByRouteRefusals(t *testing.T) {
	h := newHoldRouteAPI(t)
	h.ensureAsset("USD")
	other := h.openAccount(true)
	h.createRoute("pix.capture", paramLeg("payer", "debit", callAmount), paramLeg("settlement", "credit", callAmount))
	h.createRoute("fx.capture",
		apitypes.RouteLeg{Name: "payer", AccountParam: ptr("payer"), Direction: "debit", Asset: "USD", Amount: callAmount},
		apitypes.RouteLeg{Name: "settlement", AccountParam: ptr("settlement"), Direction: "credit", Asset: "USD", Amount: callAmount},
	)
	h.createRoute("pix.in", paramLeg("source", "debit", callAmount), paramLeg("payer", "credit", callAmount))
	h.createRoute("pix.old", paramLeg("payer", "debit", callAmount), paramLeg("settlement", "credit", callAmount))
	h.expect(h.send(http.MethodDelete, h.routesPath("/pix.old"), nil), http.StatusOK, nil)
	settlementOnly := apitypes.AccountsByParam{"settlement": h.settlement}

	hold := h.placeHold()
	refuse := func(code string, accounts apitypes.AccountsByParam, want errs.Definition) {
		t.Helper()
		h.expectProblem(h.commitByRoute(hold.Id, ids.NewV7().String(), code, "100", accounts), http.StatusUnprocessableEntity, want)
	}
	refuse("fx.capture", settlementOnly, domain.ErrRouteDoesNotConsumeHold)
	refuse("pix.in", apitypes.AccountsByParam{"source": other, "payer": h.payer}, domain.ErrRouteDoesNotConsumeHold)
	refuse("pix.capture", apitypes.AccountsByParam{"payer": other, "settlement": h.settlement}, domain.ErrRouteDoesNotConsumeHold)
	refuse("pix.old", settlementOnly, catalogapi.ErrRouteInactive)
	refuse("missing", settlementOnly, catalogapi.ErrUnknownRoute)
	refuse("pix.capture", apitypes.AccountsByParam{}, catalogapi.ErrRouteMismatch)

	code, amount := "pix.capture", "100"
	legs := []apitypes.Leg{{AccountId: h.payer, Direction: "debit", Amount: "1", Asset: "BRL"}, {AccountId: h.settlement, Direction: "credit", Amount: "1", Asset: "BRL"}}
	withLegs := apitypes.CommitHoldRequest{RouteCode: &code, Amount: &amount, Accounts: &settlementOnly, Legs: &legs}
	h.expectProblem(h.sendWithKey("/kura/v1/holds/"+hold.Id.String()+"/commit", ids.NewV7().String(), withLegs), http.StatusBadRequest, errs.ValidationFailed)
	noAmount := apitypes.CommitHoldRequest{RouteCode: &code, Accounts: &settlementOnly}
	h.expectProblem(h.sendWithKey("/kura/v1/holds/"+hold.Id.String()+"/commit", ids.NewV7().String(), noAmount), http.StatusBadRequest, errs.ValidationFailed)

	h.expectBalance(h.payer, 1000, 300)
	h.expectBalance(h.settlement, 0, 0)
	expectEvents(t, h.listEventTypes(hold.Id), ledgerpg.HoldCreatedV1)
}
