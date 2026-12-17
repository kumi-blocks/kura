package domain

import (
	"fmt"
	"slices"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/money"
)

type ReversalRequest struct {
	TransactionID ids.UUID
	ExternalID    string
	Description   string
	Metadata      map[string]string
	Legs          []Leg
}

type reversalKey struct {
	accountID  ids.UUID
	asset      money.Asset
	balanceKey string
	direction  Direction
}

func readReversalKey(e Entry) reversalKey {
	return reversalKey{accountID: e.AccountID, asset: e.Asset, balanceKey: e.BalanceKey, direction: e.Direction}
}

func (t Transaction) CheckReversible() error {
	switch {
	case t.Type == TransactionTypeReversal:
		return errs.Newf(ErrTransactionNotReversible, "Transaction %s is a reversal.", t.ID)
	case t.Type != TransactionTypePosting && t.Type != TransactionTypeHoldCommit:
		return errs.Newf(ErrTransactionNotReversible, "Transaction %s is of type %s.", t.ID, t.Type)
	case t.IsFullyReversed():
		return errs.Newf(ErrTransactionAlreadyReversed, "Transaction %s was fully reversed by %s.", t.ID, t.ReversedBy)
	}
	return nil
}

func (t Transaction) IsFullyReversed() bool {
	for _, e := range t.Entries {
		if e.ReversedAmount < e.Amount {
			return false
		}
	}
	return len(t.Entries) > 0
}

func (t Transaction) BuildReversal(req ReversalRequest) (Posting, error) {
	posting := Posting{
		LedgerID:    t.LedgerID,
		GroupID:     t.GroupID,
		ExternalID:  req.ExternalID,
		Description: req.Description,
		Metadata:    req.Metadata,
	}
	if len(req.Legs) == 0 {
		for _, e := range t.Entries {
			if remaining := e.Amount - e.ReversedAmount; remaining > 0 {
				posting.Legs = append(posting.Legs, buildMirror(Leg{AccountID: e.AccountID, Kind: e.Kind, Direction: e.Direction, Amount: remaining, Asset: e.Asset, BalanceKey: e.BalanceKey}))
			}
		}
		return posting, nil
	}
	remaining := map[reversalKey]int64{}
	for _, e := range t.Entries {
		remaining[readReversalKey(e)] += e.Amount - e.ReversedAmount
	}
	for i, leg := range req.Legs {
		key := reversalKey{accountID: leg.AccountID, asset: leg.Asset, balanceKey: leg.BalanceKey, direction: leg.Direction}
		left, ok := remaining[key]
		if !ok {
			return Posting{}, errs.Newf(errs.ValidationFailed, "legs[%d] does not match a leg of the original", i).
				WithFields(errs.FieldError{Field: fmt.Sprintf("legs[%d]", i), Code: errs.InvalidField.Code})
		}
		if leg.Amount > left {
			return Posting{}, errs.Newf(ErrReversalExceedsOriginal, "legs[%d] reverses %d and %d remains.", i, leg.Amount, left)
		}
		remaining[key] = left - leg.Amount
		posting.Legs = append(posting.Legs, buildMirror(leg))
	}
	return posting, nil
}

func buildMirror(leg Leg) Leg {
	leg.Direction = leg.Direction.Opposite()
	return leg
}

func (t Transaction) MarkReversed(reversal Transaction) Transaction {
	t.Entries = slices.Clone(t.Entries)
	for _, r := range reversal.Entries {
		key := readReversalKey(buildMirrorEntry(r))
		amount := r.Amount
		for i := range t.Entries {
			if amount == 0 {
				break
			}
			if readReversalKey(t.Entries[i]) != key {
				continue
			}
			take := min(amount, t.Entries[i].Amount-t.Entries[i].ReversedAmount)
			t.Entries[i].ReversedAmount += take
			amount -= take
		}
	}
	t.Reversals = append(slices.Clone(t.Reversals), reversal.ID)
	t.Version = int64(1 + len(t.Reversals))
	if t.IsFullyReversed() {
		t.ReversedBy = reversal.ID
	}
	return t
}

func buildMirrorEntry(e Entry) Entry {
	e.Direction = e.Direction.Opposite()
	return e
}
