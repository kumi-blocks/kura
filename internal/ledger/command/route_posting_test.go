package command

import (
	"context"
	"testing"

	"github.com/kumi-blocks/kura/internal/catalog/catalogapi"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

func addPixRoute(store *fakeStore, bank ids.UUID, version int64, status catalogapi.RouteStatus) {
	store.routes = append(store.routes, catalogapi.Route{
		Code: "pix.out", Version: version, Status: status, LedgerID: store.ledgerID,
		Legs: []catalogapi.RouteLeg{
			{Name: "payer", AccountParam: "payer", Direction: "debit", Asset: "BRL", BalanceKey: domain.DefaultBalanceKey, Amount: catalogapi.RouteAmount{Source: catalogapi.RouteAmountFromCall}},
			{Name: "bank", AccountID: bank, Direction: "credit", Asset: "BRL", BalanceKey: domain.DefaultBalanceKey, Amount: catalogapi.RouteAmount{Source: catalogapi.RouteAmountFromCall}},
		},
	})
}

func buildRoutePosting(store *fakeStore, payer ids.UUID, version, amount int64) domain.Posting {
	return domain.Posting{LedgerID: store.ledgerID, Route: &domain.RouteCall{
		Code: "pix.out", Version: version, Amount: amount, Accounts: map[string]ids.UUID{"payer": payer},
	}}
}

func TestCreateTransactionByRouteMatchesTheManualPosting(t *testing.T) {
	store := newFakeStore()
	payer, bank := store.addAccount(1000), store.addAccount(0)
	addPixRoute(store, bank, 1, "active")
	uc := newUseCase(store)

	byRoute, err := uc.Execute(context.Background(), CreateTransactionInput{IdempotencyKey: "route", Posting: buildRoutePosting(store, payer, 0, 300)})
	if err != nil {
		t.Fatal(err)
	}
	manual, err := uc.Execute(context.Background(), CreateTransactionInput{IdempotencyKey: "manual", Posting: buildTransfer(store, payer, bank, 300)})
	if err != nil {
		t.Fatal(err)
	}
	if byRoute.Transaction.RouteCode != "pix.out" || byRoute.Transaction.RouteVersion != 1 {
		t.Fatalf("route = %s v%d", byRoute.Transaction.RouteCode, byRoute.Transaction.RouteVersion)
	}
	if manual.Transaction.RouteCode != "" || manual.Transaction.RouteVersion != 0 {
		t.Fatalf("manual posting has a route")
	}
	for i, entry := range byRoute.Transaction.Entries {
		other := manual.Transaction.Entries[i]
		if entry.AccountID != other.AccountID || entry.Direction != other.Direction || entry.Amount != other.Amount ||
			entry.BalanceBefore-other.BalanceBefore != entry.BalanceAfter-other.BalanceAfter {
			t.Fatalf("entry %d: %+v vs %+v", i, entry, other)
		}
	}
}

func TestCreateTransactionByRoutePinsVersions(t *testing.T) {
	store := newFakeStore()
	payer, bank, newBank := store.addAccount(1000), store.addAccount(0), store.addAccount(0)
	addPixRoute(store, bank, 1, "active")
	addPixRoute(store, newBank, 2, "active")
	uc := newUseCase(store)

	latest, err := uc.Execute(context.Background(), CreateTransactionInput{IdempotencyKey: "a", Posting: buildRoutePosting(store, payer, 0, 10)})
	if err != nil {
		t.Fatal(err)
	}
	pinned, err := uc.Execute(context.Background(), CreateTransactionInput{IdempotencyKey: "b", Posting: buildRoutePosting(store, payer, 1, 10)})
	if err != nil {
		t.Fatal(err)
	}
	if latest.Transaction.RouteVersion != 2 || latest.Transaction.Entries[1].AccountID != newBank {
		t.Fatalf("latest = %+v", latest.Transaction)
	}
	if pinned.Transaction.RouteVersion != 1 || pinned.Transaction.Entries[1].AccountID != bank {
		t.Fatalf("pinned = %+v", pinned.Transaction)
	}
}

func TestCreateTransactionByRouteRefusals(t *testing.T) {
	store := newFakeStore()
	payer, bank := store.addAccount(1000), store.addAccount(0)
	addPixRoute(store, bank, 1, "inactive")
	uc := newUseCase(store)
	cases := []struct {
		name    string
		posting domain.Posting
		want    errs.Definition
	}{
		{"unknown route", domain.Posting{LedgerID: store.ledgerID, Route: &domain.RouteCall{Code: "nope", Amount: 1}}, catalogapi.ErrUnknownRoute},
		{"unknown ledger", domain.Posting{LedgerID: ids.NewV7(), Route: &domain.RouteCall{Code: "pix.out", Amount: 1}}, catalogapi.ErrUnknownLedger},
		{"inactive", buildRoutePosting(store, payer, 0, 1), catalogapi.ErrRouteInactive},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := uc.Execute(context.Background(), CreateTransactionInput{IdempotencyKey: tc.name, Posting: tc.posting})
			if !errs.HasCode(err, tc.want) {
				t.Fatalf("err = %v, want %s", err, tc.want.Code)
			}
		})
	}
	if len(store.saved) != 0 {
		t.Fatalf("saved %d transactions", len(store.saved))
	}
}

func TestNotedTransactionByRoute(t *testing.T) {
	store := newFakeStore()
	payer, bank := store.addAccount(0), store.addAccount(0)
	addPixRoute(store, bank, 1, "active")
	posting := buildRoutePosting(store, payer, 0, 50)
	posting.Noted = true
	out, err := newUseCase(store).Execute(context.Background(), CreateTransactionInput{IdempotencyKey: "n", Posting: posting})
	if err != nil {
		t.Fatal(err)
	}
	if out.Transaction.Type != domain.TransactionTypeNoted || out.Transaction.RouteVersion != 1 || len(out.Transaction.Entries) != 2 {
		t.Fatalf("transaction = %+v", out.Transaction)
	}
}
