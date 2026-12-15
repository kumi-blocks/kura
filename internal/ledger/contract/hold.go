package contract

import (
	"strconv"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-labs/core-kura/internal/ledger/domain"
	"github.com/kumi-labs/core-kura/internal/platform/contractkit"
)

func ToHold(h domain.Hold) ledgerrest.Hold {
	out := ledgerrest.Hold{
		Id:              contractkit.ToID(h.ID),
		LedgerId:        contractkit.ToID(h.LedgerID),
		AccountId:       contractkit.ToID(h.AccountID),
		Amount:          strconv.FormatInt(h.Amount, 10),
		Asset:           string(h.Asset),
		BalanceKey:      h.BalanceKey,
		BalanceVersion:  h.BalanceVersion,
		CommittedAmount: strconv.FormatInt(h.CommittedAmount, 10),
		Status:          ledgerrest.HoldStatus(h.Status),
		Version:         h.Version,
		CreatedAt:       contractkit.ToTimestamp(h.CreatedAt),
		Metadata:        contractkit.ToMetadata(h.Metadata),
	}
	if h.CancelReason != "" {
		reason := ledgerrest.HoldCancelReason(h.CancelReason)
		out.CancelReason = &reason
	}
	if h.ExternalID != "" {
		out.ExternalId = &h.ExternalID
	}
	if h.Description != "" {
		out.Description = &h.Description
	}
	if !h.TransactionID.IsNil() {
		transactionID := contractkit.ToID(h.TransactionID)
		out.TransactionId = &transactionID
	}
	if h.ExpiresAt != nil {
		expiresAt := contractkit.ToTimestamp(*h.ExpiresAt)
		out.ExpiresAt = &expiresAt
	}
	if h.SettledAt != nil {
		settledAt := contractkit.ToTimestamp(*h.SettledAt)
		out.SettledAt = &settledAt
	}
	return out
}

func ToCommitHoldResult(hold domain.Hold, transaction domain.Transaction) ledgerrest.CommitHoldResult {
	return ledgerrest.CommitHoldResult{Hold: ToHold(hold), Transaction: ToTransaction(transaction)}
}
