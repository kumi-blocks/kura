package command

import (
	"context"
	"testing"

	"github.com/kumi-blocks/kura/internal/fees/feesapi"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

func addPixFee(store *fakeStore, payer, revenue ids.UUID, amount int64) {
	store.fees = map[string]feesapi.Assessment{"pix.out": {Version: 4, Legs: []feesapi.Leg{
		{AccountID: payer, Direction: feesapi.LegDebit, Amount: amount, Asset: "BRL", BalanceKey: domain.DefaultBalanceKey},
		{AccountID: revenue, Direction: feesapi.LegCredit, Amount: amount, Asset: "BRL", BalanceKey: domain.DefaultBalanceKey},
	}}}
}

func TestPostingByRouteCarriesTheFeeLegsInTheSameTransaction(t *testing.T) {
	store := newFakeStore()
	payer, bank, revenue := store.addAccount(1000), store.addAccount(0), store.addAccount(0)
	addPixRoute(store, bank, 1, "active")
	addPixFee(store, payer, revenue, 15)

	out, err := newUseCase(store).Execute(context.Background(), CreateTransactionInput{IdempotencyKey: "fee", Posting: buildRoutePosting(store, payer, 0, 300)})
	if err != nil {
		t.Fatal(err)
	}
	entries := out.Transaction.Entries
	if len(entries) != 4 || entries[0].Kind != domain.EntryKindPrincipal || entries[2].Kind != domain.EntryKindFee || entries[3].Kind != domain.EntryKindFee {
		t.Fatalf("entries = %+v", entries)
	}
	if entries[2].AccountID != payer || entries[2].Amount != 15 || entries[2].BalanceBefore != 700 || entries[2].BalanceAfter != 685 {
		t.Fatalf("fee entry = %+v", entries[2])
	}
	if len(store.saved) != 1 || len(store.charges) != 1 || store.charges[0].Amount != 300 || store.charges[0].RouteCode != "pix.out" {
		t.Fatalf("saved %d, charges %+v", len(store.saved), store.charges)
	}
}

func TestPrincipalPlusFeeWithoutFundsRefusesEverything(t *testing.T) {
	store := newFakeStore()
	payer, bank, revenue := store.addAccount(1000), store.addAccount(0), store.addAccount(0)
	addPixRoute(store, bank, 1, "active")
	addPixFee(store, payer, revenue, 15)

	_, err := newUseCase(store).Execute(context.Background(), CreateTransactionInput{IdempotencyKey: "short", Posting: buildRoutePosting(store, payer, 0, 990)})
	if !errs.HasCode(err, domain.ErrInsufficientFunds) {
		t.Fatalf("err = %v", err)
	}
	if len(store.saved) != 0 || len(store.charges) != 0 || store.balances[domain.BalanceRef{AccountID: payer, Asset: "BRL", Key: domain.DefaultBalanceKey}].Posted != 1000 {
		t.Fatalf("saved %d, charges %d", len(store.saved), len(store.charges))
	}
}

func TestSimulationBuildsTheSameLegsWithoutCharging(t *testing.T) {
	store := newFakeStore()
	payer, bank, revenue := store.addAccount(1000), store.addAccount(0), store.addAccount(0)
	addPixRoute(store, bank, 1, "active")
	addPixFee(store, payer, revenue, 15)

	simulated, err := NewSimulateFees(store, newUseCase(store).keeper.clock).Execute(context.Background(), SimulateFeesInput{Posting: buildRoutePosting(store, payer, 0, 300)})
	if err != nil {
		t.Fatal(err)
	}
	if len(store.charges) != 0 || len(store.saved) != 0 || simulated.FeeVersion != 4 || simulated.RouteVersion != 1 {
		t.Fatalf("simulation charged or saved: %+v", simulated)
	}
	out, err := newUseCase(store).Execute(context.Background(), CreateTransactionInput{IdempotencyKey: "real", Posting: buildRoutePosting(store, payer, 0, 300)})
	if err != nil {
		t.Fatal(err)
	}
	if len(simulated.Legs) != len(out.Transaction.Entries) {
		t.Fatalf("simulated %d legs, posted %d", len(simulated.Legs), len(out.Transaction.Entries))
	}
	for i, leg := range simulated.Legs {
		entry := out.Transaction.Entries[i]
		if leg.AccountID != entry.AccountID || leg.ReadKind() != entry.Kind || leg.Direction != entry.Direction || leg.Amount != entry.Amount {
			t.Fatalf("leg %d: simulated %+v, posted %+v", i, leg, entry)
		}
	}
}

func TestFeeOverflowIsAnAmountOverflow(t *testing.T) {
	store := newFakeStore()
	payer, bank := store.addAccount(1000), store.addAccount(0)
	addPixRoute(store, bank, 1, "active")
	store.feeErr = feesapi.ErrFeeOverflow
	_, err := newUseCase(store).Execute(context.Background(), CreateTransactionInput{IdempotencyKey: "big", Posting: buildRoutePosting(store, payer, 0, 1)})
	if !errs.HasCode(err, domain.ErrAmountOverflow) {
		t.Fatalf("err = %v", err)
	}
}

func TestCommitByRoutePaysTheFeeFromTheAvailableBalance(t *testing.T) {
	f := newHoldFixture()
	revenue := f.store.addAccount(0)
	addPixRoute(f.store, f.payee, 1, "active")
	addPixFee(f.store, f.payer, revenue, 30)
	hold := f.placeHold(t, 300, nil)

	out, err := f.commit.Execute(context.Background(), CommitHoldInput{IdempotencyKey: "c", HoldID: hold.ID, Posting: domain.Posting{
		Route: &domain.RouteCall{Code: "pix.out", Amount: 300, Accounts: map[string]ids.UUID{}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if out.Result.Hold.CommittedAmount != 300 || len(out.Result.Transaction.Entries) != 4 {
		t.Fatalf("result = %+v", out.Result)
	}
	if got := f.store.balances[f.ref(f.payer)]; got.Posted != 670 || got.OnHold != 0 {
		t.Fatalf("payer = %+v", got)
	}
	if got := f.store.balances[f.ref(revenue)]; got.Posted != 30 {
		t.Fatalf("revenue = %+v", got)
	}
}

func TestCommitByRouteWithoutFundsForTheFeeKeepsTheHold(t *testing.T) {
	f := newHoldFixture()
	revenue := f.store.addAccount(0)
	addPixRoute(f.store, f.payee, 1, "active")
	addPixFee(f.store, f.payer, revenue, 701)
	hold := f.placeHold(t, 300, nil)

	_, err := f.commit.Execute(context.Background(), CommitHoldInput{IdempotencyKey: "c", HoldID: hold.ID, Posting: domain.Posting{
		Route: &domain.RouteCall{Code: "pix.out", Amount: 300, Accounts: map[string]ids.UUID{}},
	}})
	if !errs.HasCode(err, domain.ErrInsufficientFunds) {
		t.Fatalf("err = %v", err)
	}
	if got := f.store.holds[hold.ID]; got.Status != domain.HoldStatusPending {
		t.Fatalf("hold = %+v", got)
	}
	if got := f.store.balances[f.ref(f.payer)]; got.Posted != 1000 || got.OnHold != 300 {
		t.Fatalf("payer = %+v", got)
	}
}
