package contract

import (
	"strconv"

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/kura/internal/platform/contractkit"
)

func ToHold(h domain.Hold) apitypes.Hold {
	out := apitypes.Hold{
		ID:              contractkit.ToID(h.ID),
		LedgerID:        contractkit.ToID(h.LedgerID),
		AccountID:       contractkit.ToID(h.AccountID),
		Amount:          strconv.FormatInt(h.Amount, 10),
		Asset:           string(h.Asset),
		BalanceKey:      h.BalanceKey,
		BalanceVersion:  h.BalanceVersion,
		CommittedAmount: strconv.FormatInt(h.CommittedAmount, 10),
		Status:          apitypes.HoldStatus(h.Status),
		Version:         h.Version,
		CreatedAt:       contractkit.ToTimestamp(h.CreatedAt),
		Metadata:        contractkit.ToMetadata(h.Metadata),
	}
	if h.CancelReason != "" {
		reason := apitypes.HoldCancelReason(h.CancelReason)
		out.CancelReason = &reason
	}
	if h.ExternalID != "" {
		out.ExternalID = &h.ExternalID
	}
	if h.Description != "" {
		out.Description = &h.Description
	}
	if !h.TransactionID.IsNil() {
		transactionID := contractkit.ToID(h.TransactionID)
		out.TransactionID = &transactionID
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

func ToCommitHoldResult(hold domain.Hold, transaction domain.Transaction) apitypes.CommitHoldResult {
	return apitypes.CommitHoldResult{Hold: ToHold(hold), Transaction: ToTransaction(transaction)}
}
