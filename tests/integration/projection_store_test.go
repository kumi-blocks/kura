//go:build integration

package integration

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/page"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"

	projectionpg "github.com/kumi-blocks/kura/internal/projection/adapters/postgres"
	"github.com/kumi-blocks/kura/internal/projection/domain"
)

func newProjectionStore(t *testing.T) (*projectionpg.Store, context.Context) {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), shared.appURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	ctx := tenancy.WithTenant(context.Background(), sharedTenants.Tenants[1])
	return projectionpg.NewStore(postgres.NewDB(pool, postgres.WithSchema(productSchema, "read"))), ctx
}

func buildPostingChange(ref domain.BalanceRef, version, posted int64, at time.Time) domain.BalanceChange {
	return domain.BalanceChange{BalanceRef: ref, Version: version, SourceID: ids.NewV7(), PostedAfter: &posted, ChangedAt: at}
}

func readBalance(ctx context.Context, t *testing.T, store *projectionpg.Store, ref domain.BalanceRef) domain.Balance {
	t.Helper()
	balance, err := store.GetBalance(ctx, ref, nil)
	if err != nil {
		t.Fatal(err)
	}
	return balance
}

func TestBalanceVersionWaitsForTheMissingChange(t *testing.T) {
	store, ctx := newProjectionStore(t)
	ref := domain.BalanceRef{AccountID: ids.NewV7(), Asset: "BRL", BalanceKey: "default"}
	start := time.Now().UTC()

	if err := store.ApplyBalanceChanges(ctx, []domain.BalanceChange{buildPostingChange(ref, 2, 300, start.Add(time.Second))}); err != nil {
		t.Fatal(err)
	}
	if got := readBalance(ctx, t, store, ref); got.Version != 0 {
		t.Fatalf("version 2 without version 1 must not be visible, got %+v", got)
	}
	if err := store.ApplyBalanceChanges(ctx, []domain.BalanceChange{buildPostingChange(ref, 1, 100, start)}); err != nil {
		t.Fatal(err)
	}
	if got := readBalance(ctx, t, store, ref); got.Version != 2 || got.Posted != 300 {
		t.Fatalf("want version 2 posted 300 once the gap is filled, got %+v", got)
	}
}

func TestHoldCommitMovesPostedAndOnHoldInOneVersion(t *testing.T) {
	store, ctx := newProjectionStore(t)
	ref := domain.BalanceRef{AccountID: ids.NewV7(), Asset: "BRL", BalanceKey: "default"}
	start := time.Now().UTC()
	holdID := ids.NewV7()
	changes := []domain.BalanceChange{
		buildPostingChange(ref, 1, 1000, start),
		{BalanceRef: ref, Version: 2, SourceID: holdID, OnHoldDelta: 300, ChangedAt: start.Add(time.Second)},
		{BalanceRef: ref, Version: 3, SourceID: holdID, OnHoldDelta: -300, ChangedAt: start.Add(2 * time.Second)},
		buildPostingChange(ref, 3, 750, start.Add(2*time.Second)),
	}
	for _, change := range []domain.BalanceChange{changes[2], changes[0], changes[3], changes[1]} {
		if err := store.ApplyBalanceChanges(ctx, []domain.BalanceChange{change}); err != nil {
			t.Fatal(err)
		}
	}
	if got := readBalance(ctx, t, store, ref); got.Version != 3 || got.Posted != 750 || got.OnHold != 0 {
		t.Fatalf("want version 3 posted 750 on_hold 0, got %+v", got)
	}
	held, err := store.GetBalance(ctx, ref, new(start.Add(time.Second)))
	if err != nil {
		t.Fatal(err)
	}
	if held.Version != 2 || held.Posted != 1000 || held.OnHold != 300 || held.Available() != 700 {
		t.Fatalf("want the held balance at version 2, got %+v", held)
	}
	if _, err := store.GetBalance(ctx, ref, new(start.Add(-time.Second))); !errs.HasCode(err, errs.NotFound) {
		t.Fatalf("want not found before the first change, got %v", err)
	}
}

func TestInboxAppliesAnEventOnce(t *testing.T) {
	store, ctx := newProjectionStore(t)
	eventID := ids.NewV7()
	applied := 0
	for range 2 {
		if _, err := store.ProcessOnce(ctx, "projection-test", eventID, func(context.Context) error {
			applied++
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if applied != 1 {
		t.Fatalf("effect ran %d times", applied)
	}
	failing := ids.NewV7()
	if _, err := store.ProcessOnce(ctx, "projection-test", failing, func(context.Context) error {
		return errs.New(errs.Internal, "boom")
	}); err == nil {
		t.Fatal("want the effect error")
	}
	duplicate, err := store.ProcessOnce(ctx, "projection-test", failing, func(context.Context) error { return nil })
	if err != nil || duplicate {
		t.Fatalf("a failed effect must not be recorded: duplicate=%v err=%v", duplicate, err)
	}
}

func TestHoldsKeepTheNewestVersionAndFilter(t *testing.T) {
	store, ctx := newProjectionStore(t)
	account, other := ids.NewV7(), ids.NewV7()
	externalID := "hold-" + ids.NewV7().String()
	first, second := ids.NewV7(), ids.NewV7()
	saves := []domain.Hold{
		{ID: first, Version: 2, AccountID: account, Status: "committed", ExternalID: &externalID, Body: []byte(`{"v":2}`)},
		{ID: first, Version: 1, AccountID: account, Status: "pending", ExternalID: &externalID, Body: []byte(`{"v":1}`)},
		{ID: second, Version: 1, AccountID: account, Status: "pending", Body: []byte(`{"v":1}`)},
		{ID: ids.NewV7(), Version: 1, AccountID: other, Status: "pending", Body: []byte(`{"v":1}`)},
	}
	for _, hold := range saves {
		hold.CreatedAt = time.Now().UTC()
		if err := store.SaveHold(ctx, hold); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.GetHold(ctx, first)
	if err != nil || got.Version != 2 || got.Status != "committed" || string(got.Body) != `{"v": 2}` {
		t.Fatalf("an older event must not overwrite the hold, got %+v %v", got, err)
	}
	if _, missingErr := store.GetHold(ctx, ids.NewV7()); !errs.HasCode(missingErr, errs.NotFound) {
		t.Errorf("want not found, got %v", missingErr)
	}

	pending := "pending"
	for name, tc := range map[string]struct {
		filter domain.HoldFilter
		want   []ids.UUID
	}{
		"account":         {domain.HoldFilter{AccountID: &account}, []ids.UUID{second, first}},
		"account, status": {domain.HoldFilter{AccountID: &account, Status: &pending}, []ids.UUID{second}},
		"external id":     {domain.HoldFilter{ExternalID: &externalID}, []ids.UUID{first}},
	} {
		holds, listErr := store.ListHolds(ctx, tc.filter, page.Request{Limit: 10})
		if listErr != nil {
			t.Fatal(listErr)
		}
		gotIDs := make([]ids.UUID, 0, len(holds))
		for _, h := range holds {
			gotIDs = append(gotIDs, h.ID)
		}
		if !slices.Equal(gotIDs, tc.want) {
			t.Errorf("%s: got %v, want %v", name, gotIDs, tc.want)
		}
	}
	after, err := store.ListHolds(ctx, domain.HoldFilter{AccountID: &account}, page.Request{Limit: 10, After: &page.Cursor{ID: second}})
	if err != nil || len(after) != 1 || after[0].ID != first {
		t.Errorf("after the cursor: %+v %v", after, err)
	}
}

func TestListTransactionsFiltersByLedgerAndExternalID(t *testing.T) {
	store, ctx := newProjectionStore(t)
	ledger := ids.NewV7()
	externalID := "tx-" + ids.NewV7().String()
	older, newer, elsewhere := ids.NewV7(), ids.NewV7(), ids.NewV7()
	for _, tx := range []struct {
		id     ids.UUID
		ledger ids.UUID
		extra  string
	}{{older, ledger, `,"external_id":"` + externalID + `"`}, {newer, ledger, ``}, {elsewhere, ids.NewV7(), ``}} {
		body := `{"id":"` + tx.id.String() + `","ledger_id":"` + tx.ledger.String() + `"` + tx.extra + `}`
		if err := store.SaveTransaction(ctx, domain.Transaction{ID: tx.id, Version: 1, CreatedAt: time.Now().UTC(), Body: []byte(body)}); err != nil {
			t.Fatal(err)
		}
	}
	byLedger, err := store.ListTransactions(ctx, domain.TransactionFilter{LedgerID: &ledger}, page.Request{Limit: 10})
	if err != nil || len(byLedger) != 2 || byLedger[0].ID != newer || byLedger[1].ID != older {
		t.Fatalf("by ledger, newest first: %+v %v", byLedger, err)
	}
	byExternalID, err := store.ListTransactions(ctx, domain.TransactionFilter{ExternalID: &externalID}, page.Request{Limit: 10})
	if err != nil || len(byExternalID) != 1 || byExternalID[0].ID != older {
		t.Fatalf("by external_id: %+v %v", byExternalID, err)
	}
	limited, err := store.ListTransactions(ctx, domain.TransactionFilter{LedgerID: &ledger}, page.Request{Limit: 1})
	if err != nil || len(limited) != 2 {
		t.Fatalf("want limit+1 rows to tell has_more, got %d %v", len(limited), err)
	}
}

func TestAccountsKeepTheNewestVersionAndItsFilters(t *testing.T) {
	store, ctx := newProjectionStore(t)
	ledger, holder := ids.NewV7(), ids.NewV7()
	account := domain.Account{Snapshot: domain.Snapshot{ID: ids.NewV7(), Version: 2, Body: []byte(`{"v":2}`)}, LedgerID: ledger, HolderID: &holder, Alias: "@new"}
	stale := account
	stale.Snapshot = domain.Snapshot{ID: account.ID, Version: 1, Body: []byte(`{"v":1}`)}
	stale.Alias = "@old"
	for _, a := range []domain.Account{account, stale} {
		if err := store.SaveAccount(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := store.GetAccount(ctx, account.ID); err != nil || got.Version != 2 {
		t.Fatalf("an older event must not overwrite the account, got %+v %v", got, err)
	}
	alias := "@old"
	if old, err := store.ListAccounts(ctx, domain.AccountFilter{Alias: &alias}, page.Request{Limit: 10}); err != nil || len(old) != 0 {
		t.Errorf("the filter columns must follow the newest version, got %+v %v", old, err)
	}
	byHolder, err := store.ListAccounts(ctx, domain.AccountFilter{LedgerID: &ledger, HolderID: &holder}, page.Request{Limit: 10})
	if err != nil || len(byHolder) != 1 || byHolder[0].ID != account.ID {
		t.Errorf("by ledger and holder: %+v %v", byHolder, err)
	}
	if _, err := store.GetAccount(ctx, ids.NewV7()); !errs.HasCode(err, errs.NotFound) {
		t.Errorf("want not found, got %v", err)
	}
}

func TestHoldersFilterOnTheNewestVersion(t *testing.T) {
	store, ctx := newProjectionStore(t)
	holder := domain.Holder{Snapshot: domain.Snapshot{ID: ids.NewV7(), Version: 1, Body: []byte(`{}`)}, Type: "company", Status: "active"}
	if err := store.SaveHolder(ctx, holder); err != nil {
		t.Fatal(err)
	}
	holder.Version, holder.Status = 2, "inactive"
	if err := store.SaveHolder(ctx, holder); err != nil {
		t.Fatal(err)
	}
	inactive, company := "inactive", "company"
	holders, err := store.ListHolders(ctx, domain.HolderFilter{Type: &company, Status: &inactive}, page.Request{Limit: 200})
	if err != nil || !slices.ContainsFunc(holders, func(s domain.Snapshot) bool { return s.ID == holder.ID && s.Version == 2 }) {
		t.Errorf("holders: %+v %v", holders, err)
	}
	if got, err := store.GetHolder(ctx, holder.ID); err != nil || got.Version != 2 {
		t.Errorf("holder: %+v %v", got, err)
	}
}

func TestRoutesKeepEveryVersion(t *testing.T) {
	store, ctx := newProjectionStore(t)
	ledger := ids.NewV7()
	for _, route := range []domain.Route{
		{Snapshot: domain.Snapshot{Version: 2, Body: []byte(`{"v":2}`)}, LedgerID: ledger, Code: "pix.out"},
		{Snapshot: domain.Snapshot{Version: 1, Body: []byte(`{"v":1}`)}, LedgerID: ledger, Code: "pix.out"},
		{Snapshot: domain.Snapshot{Version: 1, Body: []byte(`{"v":1}`)}, LedgerID: ledger, Code: "boleto.in"},
	} {
		if err := store.SaveRoute(ctx, route); err != nil {
			t.Fatal(err)
		}
	}
	if latest, err := store.GetRoute(ctx, domain.RouteRef{LedgerID: ledger, Code: "pix.out"}); err != nil || latest.Version != 2 || latest.Key != "pix.out" {
		t.Fatalf("latest route: %+v %v", latest, err)
	}
	if first, err := store.GetRoute(ctx, domain.RouteRef{LedgerID: ledger, Code: "pix.out", Version: 1}); err != nil || first.Version != 1 {
		t.Fatalf("route version 1: %+v %v", first, err)
	}
	if _, err := store.GetRoute(ctx, domain.RouteRef{LedgerID: ledger, Code: "pix.out", Version: 3}); !errs.HasCode(err, errs.NotFound) {
		t.Errorf("want not found for a version not projected, got %v", err)
	}
	assertRoutePages(ctx, t, store, ledger)
}

func assertRoutePages(ctx context.Context, t *testing.T, store *projectionpg.Store, ledger ids.UUID) {
	t.Helper()
	routes, err := store.ListRoutes(ctx, ledger, page.Request{Limit: 10})
	if err != nil || len(routes) != 2 || routes[0].Key != "boleto.in" || routes[1].Key != "pix.out" || routes[1].Version != 2 {
		t.Fatalf("routes by code, latest version: %+v %v", routes, err)
	}
	if after, err := store.ListRoutes(ctx, ledger, page.Request{Limit: 10, After: &page.Cursor{Key: "boleto.in"}}); err != nil || len(after) != 1 || after[0].Key != "pix.out" {
		t.Errorf("after the cursor: %+v %v", after, err)
	}
}

func TestFeePackagesAnswerTheLatestVersion(t *testing.T) {
	store, ctx := newProjectionStore(t)
	ledger := ids.NewV7()
	for version := int64(1); version <= 2; version++ {
		if err := store.SaveFeePackage(ctx, domain.FeePackage{Snapshot: domain.Snapshot{Version: version, Body: []byte(`{}`)}, LedgerID: ledger, RouteCode: "pix.out"}); err != nil {
			t.Fatal(err)
		}
	}
	if pkg, err := store.GetFeePackage(ctx, domain.RouteRef{LedgerID: ledger, Code: "pix.out"}); err != nil || pkg.Version != 2 {
		t.Errorf("latest fee package: %+v %v", pkg, err)
	}
	if pkg, err := store.GetFeePackage(ctx, domain.RouteRef{LedgerID: ledger, Code: "pix.out", Version: 1}); err != nil || pkg.Version != 1 {
		t.Errorf("fee package version 1: %+v %v", pkg, err)
	}
	if _, err := store.GetFeePackage(ctx, domain.RouteRef{LedgerID: ledger, Code: "boleto.in"}); !errs.HasCode(err, errs.NotFound) {
		t.Errorf("want not found, got %v", err)
	}
}

func TestLedgersAndAssetsPageNewestFirst(t *testing.T) {
	store, ctx := newProjectionStore(t)
	older, newer := ids.NewV7(), ids.NewV7()
	for _, id := range []ids.UUID{older, newer} {
		if err := store.SaveLedger(ctx, domain.Ledger{Snapshot: domain.Snapshot{ID: id, Version: 1, Body: []byte(`{}`)}}); err != nil {
			t.Fatal(err)
		}
	}
	ledgers, err := store.ListLedgers(ctx, page.Request{Limit: 199, After: &page.Cursor{ID: ids.NewV7()}})
	isNewer := func(s domain.Snapshot) bool { return s.ID == newer }
	isOlder := func(s domain.Snapshot) bool { return s.ID == older }
	if err != nil || slices.IndexFunc(ledgers, isNewer) < 0 || slices.IndexFunc(ledgers, isNewer) > slices.IndexFunc(ledgers, isOlder) {
		t.Fatalf("want the newer ledger first: %v", err)
	}
	if got, getErr := store.GetLedger(ctx, newer); getErr != nil || got.ID != newer {
		t.Errorf("ledger: %+v %v", got, getErr)
	}
	code := "T" + strings.ToUpper(strings.ReplaceAll(ids.NewV7().String(), "-", "")[20:32])
	asset := domain.Asset{Snapshot: domain.Snapshot{ID: ids.NewV7(), Version: 1, Body: []byte(`{}`)}, Code: code}
	if err := store.SaveAsset(ctx, asset); err != nil {
		t.Fatal(err)
	}
	if got, getErr := store.GetAsset(ctx, code); getErr != nil || got.ID != asset.ID {
		t.Errorf("asset: %+v %v", got, getErr)
	}
	if assets, listErr := store.ListAssets(ctx, page.Request{Limit: 1}); listErr != nil || len(assets) == 0 {
		t.Errorf("assets: %+v %v", assets, listErr)
	}
}
