package command

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

var holdNow = time.Date(2026, 12, 13, 18, 55, 54, 0, time.UTC)

type holdFixture struct {
	store  *fakeStore
	clock  *clock.Fake
	create *CreateHold
	commit *CommitHold
	cancel *CancelHold
	payer  ids.UUID
	payee  ids.UUID
}

func newHoldFixture() holdFixture {
	store := newFakeStore()
	c := clock.NewFake(holdNow)
	f := holdFixture{
		store:  store,
		clock:  c,
		create: NewCreateHold(store, c),
		commit: NewCommitHold(store, c),
		cancel: NewCancelHold(store, c),
	}
	f.payer, f.payee = store.addAccount(1000), store.addAccount(0)
	return f
}

func (f holdFixture) ref(account ids.UUID) domain.BalanceRef {
	return domain.BalanceRef{AccountID: account, Asset: "BRL", Key: domain.DefaultBalanceKey}
}

func (f holdFixture) placeHold(t *testing.T, amount int64, expiresAt *time.Time) domain.Hold {
	t.Helper()
	out, err := f.create.Execute(context.Background(), CreateHoldInput{IdempotencyKey: ids.NewV7().String(), Request: domain.HoldRequest{
		LedgerID: f.store.ledgerID, AccountID: f.payer, Asset: "BRL", BalanceKey: domain.DefaultBalanceKey, Amount: amount, ExpiresAt: expiresAt,
	}})
	if err != nil {
		t.Fatalf("create hold: %v", err)
	}
	return out.Hold
}

func (f holdFixture) buildCapture(amount int64) domain.Posting {
	return domain.Posting{Legs: []domain.Leg{
		{AccountID: f.payer, Direction: domain.DirectionDebit, Amount: amount, Asset: "BRL", BalanceKey: domain.DefaultBalanceKey},
		{AccountID: f.payee, Direction: domain.DirectionCredit, Amount: amount, Asset: "BRL", BalanceKey: domain.DefaultBalanceKey},
	}}
}

func TestCreateHoldMovesAvailableToOnHold(t *testing.T) {
	f := newHoldFixture()
	hold := f.placeHold(t, 300, nil)

	balance := f.store.balances[f.ref(f.payer)]
	if balance.Posted != 1000 || balance.OnHold != 300 || balance.Version != 2 {
		t.Fatalf("balance after hold: %+v", balance)
	}
	if hold.Status != domain.HoldStatusPending || hold.Version != 1 || hold.BalanceVersion != 2 {
		t.Fatalf("unexpected hold: %+v", hold)
	}
	saved := f.store.saved[len(f.store.saved)-1]
	if saved.Type != domain.TransactionTypeHold || saved.HoldID != hold.ID || len(saved.Entries) != 0 || len(saved.BalanceChanges) != 1 {
		t.Fatalf("unexpected hold transaction: %+v", saved)
	}
	if len(f.store.published) != 0 || len(f.store.holdEvents) != 1 {
		t.Fatalf("published %d transactions and %d hold events, want 0 and 1", len(f.store.published), len(f.store.holdEvents))
	}
}

func TestCreateHoldRefusesMoreThanAvailable(t *testing.T) {
	f := newHoldFixture()
	f.placeHold(t, 600, nil)
	_, err := f.create.Execute(context.Background(), CreateHoldInput{IdempotencyKey: "k", Request: domain.HoldRequest{
		LedgerID: f.store.ledgerID, AccountID: f.payer, Asset: "BRL", BalanceKey: domain.DefaultBalanceKey, Amount: 401,
	}})
	if !errs.HasCode(err, domain.ErrInsufficientFunds) {
		t.Fatalf("got %v, want KURA-0001", err)
	}
}

func TestCreateHoldRefusesPastExpiry(t *testing.T) {
	f := newHoldFixture()
	past := holdNow.Add(-time.Second)
	_, err := f.create.Execute(context.Background(), CreateHoldInput{IdempotencyKey: "k", Request: domain.HoldRequest{
		LedgerID: f.store.ledgerID, AccountID: f.payer, Asset: "BRL", BalanceKey: domain.DefaultBalanceKey, Amount: 1, ExpiresAt: &past,
	}})
	if !errs.HasCode(err, errs.ValidationFailed) {
		t.Fatalf("got %v, want KUMI-0001", err)
	}
}

func TestPartialCommitReleasesTheRemainder(t *testing.T) {
	f := newHoldFixture()
	hold := f.placeHold(t, 300, nil)

	out, err := f.commit.Execute(context.Background(), CommitHoldInput{IdempotencyKey: "c", HoldID: hold.ID, Posting: f.buildCapture(180)})
	if err != nil {
		t.Fatal(err)
	}
	payer := f.store.balances[f.ref(f.payer)]
	if payer.Posted != 820 || payer.OnHold != 0 || payer.Version != 3 {
		t.Fatalf("payer after commit: %+v", payer)
	}
	settled := out.Result.Hold
	if settled.Status != domain.HoldStatusCommitted || settled.CommittedAmount != 180 || settled.Version != 2 ||
		settled.BalanceVersion != 3 || settled.TransactionID != out.Result.Transaction.ID {
		t.Fatalf("unexpected settled hold: %+v", settled)
	}
	entry := out.Result.Transaction.Entries[0]
	if out.Result.Transaction.Type != domain.TransactionTypeHoldCommit || entry.OnHoldBefore != 300 || entry.OnHoldAfter != 0 {
		t.Fatalf("unexpected commit transaction: %+v", out.Result.Transaction)
	}
}

func TestCommitRefusesMoreThanTheHold(t *testing.T) {
	f := newHoldFixture()
	hold := f.placeHold(t, 300, nil)
	_, err := f.commit.Execute(context.Background(), CommitHoldInput{IdempotencyKey: "c", HoldID: hold.ID, Posting: f.buildCapture(301)})
	if !errs.HasCode(err, domain.ErrCommitExceedsHold) {
		t.Fatalf("got %v, want KURA-0012", err)
	}
	if f.store.holds[hold.ID].Status != domain.HoldStatusPending {
		t.Fatal("a refused commit settled the hold")
	}
}

func TestCommitRefusesDecreasingLegsElsewhere(t *testing.T) {
	f := newHoldFixture()
	other := f.store.addAccount(1000)
	hold := f.placeHold(t, 300, nil)
	posting := f.buildCapture(100)
	posting.Legs[0].AccountID = other
	_, err := f.commit.Execute(context.Background(), CommitHoldInput{IdempotencyKey: "c", HoldID: hold.ID, Posting: posting})
	if !errs.HasCode(err, errs.ValidationFailed) {
		t.Fatalf("got %v, want KUMI-0001", err)
	}
}

func TestSettledHoldCannotBeSettledAgain(t *testing.T) {
	f := newHoldFixture()
	hold := f.placeHold(t, 300, nil)
	if _, err := f.cancel.Execute(context.Background(), CancelHoldInput{IdempotencyKey: "x", HoldID: hold.ID}); err != nil {
		t.Fatal(err)
	}
	_, err := f.commit.Execute(context.Background(), CommitHoldInput{IdempotencyKey: "c", HoldID: hold.ID, Posting: f.buildCapture(1)})
	if !errs.HasCode(err, domain.ErrHoldAlreadySettled) {
		t.Fatalf("commit after cancel: got %v, want KURA-0003", err)
	}
	_, err = f.cancel.Execute(context.Background(), CancelHoldInput{IdempotencyKey: "y", HoldID: hold.ID})
	if !errs.HasCode(err, domain.ErrHoldAlreadySettled) {
		t.Fatalf("second cancel: got %v, want KURA-0003", err)
	}
}

func TestCancelReleasesAndReplays(t *testing.T) {
	f := newHoldFixture()
	hold := f.placeHold(t, 300, nil)
	in := CancelHoldInput{IdempotencyKey: "x", HoldID: hold.ID}

	first, err := f.cancel.Execute(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if b := f.store.balances[f.ref(f.payer)]; b.OnHold != 0 || b.Posted != 1000 || b.Version != 3 {
		t.Fatalf("balance after cancel: %+v", b)
	}
	second, err := f.cancel.Execute(context.Background(), in)
	if first.Hold.CancelReason != domain.HoldCancelRequested {
		t.Fatalf("cancel reason %q, want requested", first.Hold.CancelReason)
	}
	if err != nil || !second.Replayed || second.Hold.Version != first.Hold.Version || second.Hold.Status != domain.HoldStatusCanceled {
		t.Fatalf("replay: %+v %v", second, err)
	}
	if stored := f.store.idem[CancelHoldOperation+"x"]; stored.Status != http.StatusOK {
		t.Fatalf("stored status %d, want 200", stored.Status)
	}
}

func TestCommitOfExpiredHoldCancelsIt(t *testing.T) {
	f := newHoldFixture()
	expiresAt := holdNow.Add(time.Minute)
	hold := f.placeHold(t, 300, &expiresAt)
	f.clock.Advance(time.Minute)

	_, err := f.commit.Execute(context.Background(), CommitHoldInput{IdempotencyKey: "c", HoldID: hold.ID, Posting: f.buildCapture(100)})
	if !errs.HasCode(err, domain.ErrHoldAlreadySettled) {
		t.Fatalf("got %v, want KURA-0003", err)
	}
	if got := f.store.holds[hold.ID]; got.Status != domain.HoldStatusCanceled || got.CancelReason != domain.HoldCancelExpired {
		t.Fatalf("expired hold is %s (%q), want canceled (expired)", got.Status, got.CancelReason)
	}
	if b := f.store.balances[f.ref(f.payer)]; b.OnHold != 0 || b.Posted != 1000 {
		t.Fatalf("balance after expiry: %+v", b)
	}
	last := f.store.holdEvents[len(f.store.holdEvents)-1]
	if last.Status != domain.HoldStatusCanceled {
		t.Fatalf("last hold event is %s, want canceled", last.Status)
	}
}
