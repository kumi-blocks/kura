package contract

import (
	"strconv"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-labs/core-kura/internal/ledger/domain"
	"github.com/kumi-labs/core-kura/internal/platform/contractkit"
)

func ToTransaction(t domain.Transaction) ledgerrest.Transaction {
	out := ledgerrest.Transaction{
		Id:        contractkit.ToID(t.ID),
		LedgerId:  contractkit.ToID(t.LedgerID),
		Type:      ledgerrest.TransactionType(t.Type),
		Version:   t.Version,
		CreatedAt: t.CreatedAt.UTC(),
		Entries:   make([]ledgerrest.Entry, 0, len(t.Entries)),
	}
	if t.ExternalID != "" {
		out.ExternalId = &t.ExternalID
	}
	if t.Description != "" {
		out.Description = &t.Description
	}
	if t.RouteCode != "" {
		out.RouteCode = &t.RouteCode
	}
	if t.RouteVersion > 0 {
		out.RouteVersion = &t.RouteVersion
	}
	if !t.HoldID.IsNil() {
		holdID := contractkit.ToID(t.HoldID)
		out.HoldId = &holdID
	}
	if !t.ReversalOf.IsNil() {
		reversalOf := contractkit.ToID(t.ReversalOf)
		out.ReversalOf = &reversalOf
	}
	if !t.ReversedBy.IsNil() {
		reversedBy := contractkit.ToID(t.ReversedBy)
		out.ReversedBy = &reversedBy
	}
	if !t.ScheduledTransactionID.IsNil() {
		scheduledTransactionID := contractkit.ToID(t.ScheduledTransactionID)
		out.ScheduledTransactionId = &scheduledTransactionID
	}
	out.Metadata = contractkit.ToMetadata(t.Metadata)
	if !t.GroupID.IsNil() {
		groupID := contractkit.ToID(t.GroupID)
		out.GroupId = &groupID
	}
	if len(t.Reversals) > 0 {
		reversals := make([]ledgerrest.Id, 0, len(t.Reversals))
		for _, reversalID := range t.Reversals {
			reversals = append(reversals, contractkit.ToID(reversalID))
		}
		out.Reversals = &reversals
	}
	for _, e := range t.Entries {
		out.Entries = append(out.Entries, toEntry(t.Type, e))
	}
	return out
}

func toEntry(kind domain.TransactionType, e domain.Entry) ledgerrest.Entry {
	out := ledgerrest.Entry{
		Id:         contractkit.ToID(e.ID),
		AccountId:  contractkit.ToID(e.AccountID),
		Kind:       ledgerrest.EntryKind(e.Kind),
		Direction:  ledgerrest.Direction(e.Direction),
		Amount:     strconv.FormatInt(e.Amount, 10),
		Asset:      string(e.Asset),
		BalanceKey: e.BalanceKey,
	}
	if kind != domain.TransactionTypeNoted {
		before, after, version := strconv.FormatInt(e.BalanceBefore, 10), strconv.FormatInt(e.BalanceAfter, 10), e.Version
		out.BalanceBefore, out.BalanceAfter, out.Version = &before, &after, &version
	}
	if e.ReversedAmount > 0 {
		reversed := strconv.FormatInt(e.ReversedAmount, 10)
		out.ReversedAmount = &reversed
	}
	return out
}
