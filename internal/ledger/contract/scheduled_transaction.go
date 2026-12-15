package contract

import (
	"strconv"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-labs/core-kura/internal/ledger/domain"
	"github.com/kumi-labs/core-kura/internal/platform/contractkit"
)

func ToScheduledTransaction(s domain.ScheduledTransaction) ledgerrest.ScheduledTransaction {
	p := s.Posting
	out := ledgerrest.ScheduledTransaction{
		Id:        contractkit.ToID(s.ID),
		LedgerId:  contractkit.ToID(p.LedgerID),
		Status:    ledgerrest.ScheduledTransactionStatus(s.Status),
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
		legs := make([]ledgerrest.Leg, 0, len(p.Legs))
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
		failure := ledgerrest.ScheduledTransactionFailure{Code: string(s.FailureCode)}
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

func addRouteCall(out *ledgerrest.ScheduledTransaction, call domain.RouteCall) {
	code, amount := call.Code, strconv.FormatInt(call.Amount, 10)
	out.RouteCode, out.Amount = &code, &amount
	if call.Version > 0 {
		version := call.Version
		out.RouteVersion = &version
	}
	if len(call.Accounts) > 0 {
		accounts := make(map[string]ledgerrest.Id, len(call.Accounts))
		for param, accountID := range call.Accounts {
			accounts[param] = contractkit.ToID(accountID)
		}
		out.Accounts = &accounts
	}
}

func toLeg(leg domain.Leg) ledgerrest.Leg {
	balanceKey := leg.BalanceKey
	return ledgerrest.Leg{
		AccountId:  contractkit.ToID(leg.AccountID),
		Direction:  ledgerrest.Direction(leg.Direction),
		Amount:     strconv.FormatInt(leg.Amount, 10),
		Asset:      string(leg.Asset),
		BalanceKey: &balanceKey,
	}
}
