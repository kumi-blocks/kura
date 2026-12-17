package contract

import (
	"strconv"

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/kura/internal/platform/contractkit"
)

func ToScheduledTransaction(s domain.ScheduledTransaction) apitypes.ScheduledTransaction {
	p := s.Posting
	out := apitypes.ScheduledTransaction{
		Id:        contractkit.ToID(s.ID),
		LedgerId:  contractkit.ToID(p.LedgerID),
		Status:    apitypes.ScheduledTransactionStatus(s.Status),
		ExecuteAt: contractkit.ToTimestamp(s.ExecuteAt),
		Version:   s.Version,
		CreatedAt: contractkit.ToTimestamp(s.CreatedAt),
		Metadata:  contractkit.ToMetadata(p.Metadata),
	}
	if p.ExternalID != "" {
		out.ExternalId = &p.ExternalID
	}
	if p.Description != "" {
		out.Description = &p.Description
	}
	if !p.GroupID.IsNil() {
		groupID := contractkit.ToID(p.GroupID)
		out.GroupId = &groupID
	}
	if p.Route != nil {
		addRouteCall(&out, *p.Route)
	} else {
		legs := make([]apitypes.Leg, 0, len(p.Legs))
		for _, leg := range p.Legs {
			legs = append(legs, toLeg(leg))
		}
		out.Legs = &legs
	}
	if !s.TransactionID.IsNil() {
		transactionID := contractkit.ToID(s.TransactionID)
		out.TransactionId = &transactionID
	}
	if s.FailureCode != "" {
		failure := apitypes.ScheduledTransactionFailure{Code: string(s.FailureCode)}
		if s.FailureDetail != "" {
			failure.Detail = &s.FailureDetail
		}
		out.Failure = &failure
	}
	if s.ExecutedAt != nil {
		executedAt := contractkit.ToTimestamp(*s.ExecutedAt)
		out.ExecutedAt = &executedAt
	}
	if s.CanceledAt != nil {
		canceledAt := contractkit.ToTimestamp(*s.CanceledAt)
		out.CanceledAt = &canceledAt
	}
	return out
}

func addRouteCall(out *apitypes.ScheduledTransaction, call domain.RouteCall) {
	code, amount := call.Code, strconv.FormatInt(call.Amount, 10)
	out.RouteCode, out.Amount = &code, &amount
	if call.Version > 0 {
		version := call.Version
		out.RouteVersion = &version
	}
	if len(call.Accounts) > 0 {
		accounts := make(apitypes.AccountsByParam, len(call.Accounts))
		for param, accountID := range call.Accounts {
			accounts[param] = contractkit.ToID(accountID)
		}
		out.Accounts = &accounts
	}
}

func toLeg(leg domain.Leg) apitypes.Leg {
	balanceKey := leg.BalanceKey
	return apitypes.Leg{
		AccountId:  contractkit.ToID(leg.AccountID),
		Direction:  apitypes.Direction(leg.Direction),
		Amount:     strconv.FormatInt(leg.Amount, 10),
		Asset:      string(leg.Asset),
		BalanceKey: &balanceKey,
	}
}
