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

func (t *fakeTx) LockReversal(context.Context, ids.UUID) error {
	return nil
}

func (t *fakeTx) LoadTransaction(_ context.Context, transactionID ids.UUID) (domain.Transaction, error) {
	for _, saved := range t.store.saved {
		if saved.ID != transactionID {
			continue
		}
		for _, other := range t.store.saved {
			if other.ReversalOf == transactionID {
				saved = saved.MarkReversed(other)
			}
		}
		return saved, nil
	}
	return domain.Transaction{}, errs.New(errs.NotFound, "")
}

func (t *fakeTx) PublishTransactionReversed(_ context.Context, original domain.Transaction) error {
	t.store.reversed = append(t.store.reversed, original)
	return nil
}

type reversalFixture struct {
	store   *fakeStore
	create  *CreateTransaction
	reverse *ReverseTransaction
	payer   ids.UUID
	payee   ids.UUID
}

func newReversalFixture() reversalFixture {
	store := newFakeStore()
	c := clock.NewFake(time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC))
	f := reversalFixture{store: store, create: NewCreateTransaction(store, c), reverse: NewReverseTransaction(store, c)}
	f.payer, f.payee = store.addAccount(1000), store.addAccount(0)
	return f
}

func (f reversalFixture) transfer(t *testing.T, from, to ids.UUID, amount int64) domain.Transaction {
	t.Helper()
	out, err := f.create.Execute(context.Background(), CreateTransactionInput{IdempotencyKey: ids.NewV7().String(), Posting: buildTransfer(f.store, from, to, amount)})
	if err != nil {
		t.Fatalf("transfer: %v", err)
	}
	return out.Transaction
}

func (f reversalFixture) reverseWithKey(key string, id ids.UUID) (CreateTransactionOutput, error) {
	return f.reverse.Execute(context.Background(), ReverseTransactionInput{IdempotencyKey: key, Request: domain.ReversalRequest{TransactionID: id, Description: "refund"}})
}

func (f reversalFixture) posted(account ids.UUID) int64 {
	return f.store.balances[domain.BalanceRef{AccountID: account, Asset: "BRL", Key: domain.DefaultBalanceKey}].Posted
}

func TestReverseTransactionMirrorsLegsAndPublishesBoth(t *testing.T) {
	f := newReversalFixture()
	original := f.transfer(t, f.payer, f.payee, 300)

	out, err := f.reverseWithKey("rev-1", original.ID)
	if err != nil {
		t.Fatalf("reverse: %v", err)
	}
	reversal := out.Transaction
	if reversal.Type != domain.TransactionTypeReversal || reversal.ReversalOf != original.ID || reversal.Description != "refund" {
		t.Fatalf("unexpected reversal header: %+v", reversal)
	}
	assertMirrors(t, original, reversal)
	if f.posted(f.payer) != 1000 || f.posted(f.payee) != 0 {
		t.Fatalf("balances after reversal: payer %d payee %d", f.posted(f.payer), f.posted(f.payee))
	}
	if len(f.store.published) != 2 || f.store.published[1].ID != reversal.ID {
		t.Fatalf("published %d transactions, want the original and the reversal", len(f.store.published))
	}
	if len(f.store.reversed) != 1 || f.store.reversed[0].ReversedBy != reversal.ID || f.store.reversed[0].Version != 2 {
		t.Fatalf("unexpected reversed event: %+v", f.store.reversed)
	}
}

func TestReverseTransactionRefusals(t *testing.T) {
	f := newReversalFixture()
	original := f.transfer(t, f.payer, f.payee, 300)
	first, err := f.reverseWithKey("rev-1", original.ID)
	if err != nil {
		t.Fatalf("reverse: %v", err)
	}
	spent := f.transfer(t, f.payer, f.payee, 1000)
	f.transfer(t, f.payee, f.payer, 600)

	tests := []struct {
		name string
		id   ids.UUID
		want errs.Definition
	}{
		{"twice", original.ID, domain.ErrTransactionAlreadyReversed},
		{"a reversal", first.Transaction.ID, domain.ErrTransactionNotReversible},
		{"unknown", ids.NewV7(), errs.NotFound},
		{"receiver lacks funds", spent.ID, domain.ErrInsufficientFunds},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := f.reverseWithKey(ids.NewV7().String(), tt.id)
			if !errs.HasCode(err, tt.want) {
				t.Fatalf("got %v, want %s", err, tt.want.Code)
			}
		})
	}
}

func TestReverseTransactionReplaysAndRequiresKey(t *testing.T) {
	f := newReversalFixture()
	original := f.transfer(t, f.payer, f.payee, 300)
	first, err := f.reverseWithKey("rev-1", original.ID)
	if err != nil {
		t.Fatalf("reverse: %v", err)
	}
	again, err := f.reverseWithKey("rev-1", original.ID)
	if err != nil || !again.Replayed || again.Transaction.ID != first.Transaction.ID {
		t.Fatalf("replay: %+v %v", again, err)
	}
	if _, err := f.reverseWithKey("", original.ID); !errs.HasCode(err, errs.IdempotencyKeyRequired) {
		t.Fatalf("got %v, want idempotency key required", err)
	}
	stored := f.store.idem[ReverseTransactionOperation+"rev-1"]
	if stored.Status != http.StatusCreated {
		t.Fatalf("stored status %d", stored.Status)
	}
}

func TestReverseHoldCommit(t *testing.T) {
	f := newHoldFixture()
	reverse := NewReverseTransaction(f.store, f.clock)
	hold := f.placeHold(t, 400, nil)
	committed, err := f.commit.Execute(context.Background(), CommitHoldInput{IdempotencyKey: "c", HoldID: hold.ID, Posting: f.buildCapture(250)})
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	out, err := reverse.Execute(context.Background(), ReverseTransactionInput{IdempotencyKey: "r", Request: domain.ReversalRequest{TransactionID: committed.Result.Transaction.ID}})
	if err != nil {
		t.Fatalf("reverse hold commit: %v", err)
	}
	payer := f.store.balances[f.ref(f.payer)]
	if payer.Posted != 1000 || payer.OnHold != 0 || out.Transaction.ReversalOf != committed.Result.Transaction.ID {
		t.Fatalf("payer after reversal: %+v", payer)
	}
	if _, err := reverse.Execute(context.Background(), ReverseTransactionInput{IdempotencyKey: "h", Request: domain.ReversalRequest{TransactionID: f.store.saved[0].ID}}); !errs.HasCode(err, domain.ErrTransactionNotReversible) {
		t.Fatalf("reversing the internal hold transaction: got %v", err)
	}
}

func assertMirrors(t *testing.T, original, reversal domain.Transaction) {
	t.Helper()
	if len(reversal.Entries) != len(original.Entries) {
		t.Fatalf("reversal has %d entries, original %d", len(reversal.Entries), len(original.Entries))
	}
	for i, e := range reversal.Entries {
		o := original.Entries[i]
		if e.AccountID != o.AccountID || e.Amount != o.Amount || e.Direction != o.Direction.Opposite() {
			t.Fatalf("entry %d does not mirror the original: %+v vs %+v", i, e, o)
		}
	}
}

func (f reversalFixture) reversePart(id ids.UUID, amount int64) (CreateTransactionOutput, error) {
	return f.reverse.Execute(context.Background(), ReverseTransactionInput{IdempotencyKey: ids.NewV7().String(), Request: domain.ReversalRequest{
		TransactionID: id,
		Legs: []domain.Leg{
			{AccountID: f.payer, Direction: domain.DirectionDebit, Amount: amount, Asset: "BRL", BalanceKey: domain.DefaultBalanceKey},
			{AccountID: f.payee, Direction: domain.DirectionCredit, Amount: amount, Asset: "BRL", BalanceKey: domain.DefaultBalanceKey},
		},
	}})
}

func TestPartialReversalsNeverExceedTheOriginal(t *testing.T) {
	f := newReversalFixture()
	original := f.transfer(t, f.payer, f.payee, 300)

	if _, err := f.reversePart(original.ID, 100); err != nil {
		t.Fatalf("first part: %v", err)
	}
	if _, err := f.reversePart(original.ID, 201); !errs.HasCode(err, domain.ErrReversalExceedsOriginal) {
		t.Fatalf("over the remainder: got %v", err)
	}
	last, err := f.reversePart(original.ID, 200)
	if err != nil {
		t.Fatalf("second part: %v", err)
	}
	if _, err := f.reversePart(original.ID, 1); !errs.HasCode(err, domain.ErrTransactionAlreadyReversed) {
		t.Fatalf("after full reversal: got %v", err)
	}
	if f.posted(f.payer) != 1000 || f.posted(f.payee) != 0 {
		t.Fatalf("balances: payer %d payee %d", f.posted(f.payer), f.posted(f.payee))
	}
	final := f.store.reversed[len(f.store.reversed)-1]
	if len(f.store.reversed) != 2 || final.Version != 3 || final.ReversedBy != last.Transaction.ID || final.Entries[0].ReversedAmount != 300 {
		t.Fatalf("reversed events: %+v", f.store.reversed)
	}
}

func TestReversalKeepsTheGroup(t *testing.T) {
	f := newReversalFixture()
	posting := buildTransfer(f.store, f.payer, f.payee, 50)
	posting.GroupID = ids.NewV7()
	original, err := f.create.Execute(context.Background(), CreateTransactionInput{IdempotencyKey: "g", Posting: posting})
	if err != nil || original.Transaction.GroupID != posting.GroupID {
		t.Fatalf("create: %+v %v", original.Transaction, err)
	}
	out, err := f.reverseWithKey("r", original.Transaction.ID)
	if err != nil || out.Transaction.GroupID != posting.GroupID {
		t.Fatalf("reversal group: %s %v", out.Transaction.GroupID, err)
	}
}

func TestNotedTransactionMovesNoBalance(t *testing.T) {
	f := newReversalFixture()
	posting := buildTransfer(f.store, f.payer, f.payee, 5000)
	posting.Noted = true
	out, err := f.create.Execute(context.Background(), CreateTransactionInput{IdempotencyKey: "n", Posting: posting})
	if err != nil {
		t.Fatalf("noted: %v", err)
	}
	if out.Transaction.Type != domain.TransactionTypeNoted || len(out.Transaction.Entries) != 2 || f.posted(f.payer) != 1000 || f.posted(f.payee) != 0 {
		t.Fatalf("noted transaction %+v moved balances: payer %d payee %d", out.Transaction, f.posted(f.payer), f.posted(f.payee))
	}
	if len(f.store.published) != 1 {
		t.Fatalf("published %d, want 1", len(f.store.published))
	}
	if _, err := f.reverseWithKey("rn", out.Transaction.ID); !errs.HasCode(err, domain.ErrTransactionNotReversible) {
		t.Fatalf("reversing a noted transaction: got %v", err)
	}
	unbalanced := buildTransfer(f.store, f.payer, f.payee, 1)
	unbalanced.Noted, unbalanced.Legs[0].Amount = true, 2
	if _, err := f.create.Execute(context.Background(), CreateTransactionInput{IdempotencyKey: "u", Posting: unbalanced}); !errs.HasCode(err, domain.ErrUnbalancedTransaction) {
		t.Fatalf("unbalanced noted: got %v", err)
	}
}
