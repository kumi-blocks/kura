package contract

import (
	"strconv"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"

	"github.com/kumi-labs/core-kura/internal/platform/contractkit"
	"github.com/kumi-labs/core-kura/internal/projection/domain"
)

func ToBalance(b domain.Balance) ledgerrest.Balance {
	out := ledgerrest.Balance{
		AccountId:  contractkit.ToID(b.AccountID),
		Asset:      b.Asset,
		BalanceKey: b.BalanceKey,
		Posted:     strconv.FormatInt(b.Posted, 10),
		OnHold:     strconv.FormatInt(b.OnHold, 10),
		Available:  strconv.FormatInt(b.Available(), 10),
		Version:    b.Version,
		UpdatedAt:  contractkit.ToTimestamp(b.UpdatedAt),
	}
	if b.OverdraftLimit != nil {
		limit := strconv.FormatInt(*b.OverdraftLimit, 10)
		out.OverdraftLimit = &limit
	}
	return out
}

func ToStatementEntry(e domain.StatementEntry) ledgerrest.StatementEntry {
	out := ledgerrest.StatementEntry{
		EntryId:       contractkit.ToID(e.EntryID),
		TransactionId: contractkit.ToID(e.TransactionID),
		Kind:          ledgerrest.EntryKind(e.Kind),
		Direction:     ledgerrest.Direction(e.Direction),
		Amount:        strconv.FormatInt(e.Amount, 10),
		Asset:         e.Asset,
		BalanceKey:    e.BalanceKey,
		BalanceBefore: strconv.FormatInt(e.BalanceBefore, 10),
		BalanceAfter:  strconv.FormatInt(e.BalanceAfter, 10),
		Version:       e.Version,
		CreatedAt:     contractkit.ToTimestamp(e.CreatedAt),
	}
	if e.Description != "" {
		description := e.Description
		out.Description = &description
	}
	if !e.GroupID.IsNil() {
		groupID := contractkit.ToID(e.GroupID)
		out.GroupId = &groupID
	}
	if !e.ReversalOf.IsNil() {
		reversalOf := contractkit.ToID(e.ReversalOf)
		out.ReversalOf = &reversalOf
	}
	if e.ReversedAmount > 0 {
		reversed := strconv.FormatInt(e.ReversedAmount, 10)
		out.ReversedAmount = &reversed
	}
	if !e.ReversedBy.IsNil() {
		reversedBy := contractkit.ToID(e.ReversedBy)
		out.ReversedBy = &reversedBy
	}
	return out
}
