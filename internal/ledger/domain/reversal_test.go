package domain

import (
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

func buildOriginal() (Transaction, ids.UUID, ids.UUID) {
	payer, payee := ids.NewV7(), ids.NewV7()
	return Transaction{
		ID: ids.NewV7(), Type: TransactionTypePosting, GroupID: ids.NewV7(), Version: 1,
		Entries: []Entry{
			{AccountID: payer, Direction: DirectionDebit, Amount: 100, Asset: "BRL", BalanceKey: DefaultBalanceKey},
			{AccountID: payee, Direction: DirectionCredit, Amount: 60, Asset: "BRL", BalanceKey: DefaultBalanceKey},
			{AccountID: payee, Direction: DirectionCredit, Amount: 40, Asset: "BRL", BalanceKey: DefaultBalanceKey},
		},
	}, payer, payee
}

func TestBuildReversalOfEverythingThatRemains(t *testing.T) {
	original, payer, _ := buildOriginal()
	original.Entries[0].ReversedAmount = 30
	posting, err := original.BuildReversal(ReversalRequest{Description: "refund"})
	if err != nil {
		t.Fatal(err)
	}
	if posting.GroupID != original.GroupID || posting.Description != "refund" || len(posting.Legs) != 3 {
		t.Fatalf("unexpected posting: %+v", posting)
	}
	if leg := posting.Legs[0]; leg.AccountID != payer || leg.Direction != DirectionCredit || leg.Amount != 70 {
		t.Fatalf("first leg = %+v", leg)
	}
}

func TestBuildPartialReversal(t *testing.T) {
	original, payer, payee := buildOriginal()
	tests := []struct {
		name string
		legs []Leg
		want errs.Definition
	}{
		{"within the original", []Leg{buildLeg(payer, DirectionDebit, 80, "BRL"), buildLeg(payee, DirectionCredit, 80, "BRL")}, errs.Definition{}},
		{"exactly the original", []Leg{buildLeg(payer, DirectionDebit, 100, "BRL"), buildLeg(payee, DirectionCredit, 100, "BRL")}, errs.Definition{}},
		{"over the original", []Leg{buildLeg(payer, DirectionDebit, 101, "BRL"), buildLeg(payee, DirectionCredit, 101, "BRL")}, ErrReversalExceedsOriginal},
		{"over across two legs", []Leg{buildLeg(payer, DirectionDebit, 60, "BRL"), buildLeg(payer, DirectionDebit, 41, "BRL"), buildLeg(payee, DirectionCredit, 101, "BRL")}, ErrReversalExceedsOriginal},
		{"wrong direction", []Leg{buildLeg(payer, DirectionCredit, 10, "BRL"), buildLeg(payee, DirectionDebit, 10, "BRL")}, errs.ValidationFailed},
		{"other account", []Leg{buildLeg(ids.NewV7(), DirectionDebit, 10, "BRL"), buildLeg(payee, DirectionCredit, 10, "BRL")}, errs.ValidationFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			posting, err := original.BuildReversal(ReversalRequest{Legs: tt.legs})
			assertCode(t, err, tt.want)
			if err == nil && posting.Legs[0].Direction != DirectionCredit {
				t.Fatalf("legs are not mirrored: %+v", posting.Legs)
			}
		})
	}
}

func TestMarkReversedAccumulatesUntilFull(t *testing.T) {
	original, payer, payee := buildOriginal()
	first := Transaction{ID: ids.NewV7(), Entries: []Entry{
		{AccountID: payer, Direction: DirectionCredit, Amount: 70, Asset: "BRL", BalanceKey: DefaultBalanceKey},
		{AccountID: payee, Direction: DirectionDebit, Amount: 70, Asset: "BRL", BalanceKey: DefaultBalanceKey},
	}}
	partial := original.MarkReversed(first)
	if partial.Version != 2 || !partial.ReversedBy.IsNil() || partial.Entries[1].ReversedAmount != 60 || partial.Entries[2].ReversedAmount != 10 {
		t.Fatalf("after the first reversal: %+v", partial)
	}
	assertCode(t, partial.CheckReversible(), errs.Definition{})
	if original.Entries[1].ReversedAmount != 0 {
		t.Fatal("MarkReversed changed the receiver's entries")
	}
	rest, err := partial.BuildReversal(ReversalRequest{})
	if err != nil {
		t.Fatal(err)
	}
	full := partial.MarkReversed(Transaction{ID: ids.NewV7(), Entries: toEntries(rest.Legs)})
	if full.Version != 3 || full.ReversedBy.IsNil() || len(full.Reversals) != 2 || !full.IsFullyReversed() {
		t.Fatalf("after the second reversal: %+v", full)
	}
	assertCode(t, full.CheckReversible(), ErrTransactionAlreadyReversed)
}

func TestCheckReversibleRefusesTypes(t *testing.T) {
	for _, kind := range []TransactionType{TransactionTypeReversal, TransactionTypeNoted, TransactionTypeHold} {
		assertCode(t, Transaction{Type: kind}.CheckReversible(), ErrTransactionNotReversible)
	}
}

func toEntries(legs []Leg) []Entry {
	entries := make([]Entry, 0, len(legs))
	for _, leg := range legs {
		entries = append(entries, Entry{AccountID: leg.AccountID, Direction: leg.Direction, Amount: leg.Amount, Asset: leg.Asset, BalanceKey: leg.BalanceKey})
	}
	return entries
}
