package contract

import (
	"testing"
	"time"

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

var scheduledAt = time.Date(2027, 1, 5, 12, 0, 0, 0, time.UTC)

func TestToScheduledTransactionWithLegs(t *testing.T) {
	from, to, groupID := ids.NewV7(), ids.NewV7(), ids.NewV7()
	executedAt := scheduledAt.Add(1204 * time.Millisecond)
	s := domain.ScheduledTransaction{
		ID: ids.NewV7(), Status: domain.ScheduledTransactionFailed, ExecuteAt: scheduledAt, Version: 2,
		CreatedAt: scheduledAt.Add(-time.Hour), ExecutedAt: &executedAt,
		FailureCode: domain.ErrInsufficientFunds.Code, FailureDetail: "not enough",
		Posting: domain.Posting{
			LedgerID: ids.NewV7(), GroupID: groupID, ExternalID: "rent", Description: "Rent", Metadata: map[string]string{"k": "v"},
			Legs: []domain.Leg{
				{AccountID: from, Direction: domain.DirectionDebit, Amount: 250000, Asset: "BRL", BalanceKey: domain.DefaultBalanceKey},
				{AccountID: to, Direction: domain.DirectionCredit, Amount: 250000, Asset: "BRL", BalanceKey: "cash"},
			},
		},
	}

	got := ToScheduledTransaction(s)

	expectFailedHeader(t, got, executedAt)
	expectLegs(t, got)
}

func expectFailedHeader(t *testing.T, got apitypes.ScheduledTransaction, executedAt time.Time) {
	t.Helper()
	if got.Status != apitypes.ScheduledTransactionStatusFailed || got.Version != 2 || *got.ExternalID != "rent" || *got.Description != "Rent" ||
		got.GroupID == nil || (*got.Metadata)["k"] != "v" || !got.ExecutedAt.Equal(executedAt) || got.CanceledAt != nil || got.TransactionID != nil {
		t.Fatalf("got %+v", got)
	}
	if got.Failure == nil || got.Failure.Code != "KURA-0001" || *got.Failure.Detail != "not enough" {
		t.Fatalf("failure %+v", got.Failure)
	}
}

func expectLegs(t *testing.T, got apitypes.ScheduledTransaction) {
	t.Helper()
	legs := *got.Legs
	if len(legs) != 2 || legs[0].Amount != "250000" || *legs[0].BalanceKey != "default" || *legs[1].BalanceKey != "cash" || legs[1].Direction != apitypes.DirectionCredit {
		t.Fatalf("legs %+v", legs)
	}
	if got.RouteCode != nil || got.Amount != nil || got.Accounts != nil {
		t.Fatal("a posting by legs shows route fields")
	}
}

func TestToScheduledTransactionWithRoute(t *testing.T) {
	payer, transactionID := ids.NewV7(), ids.NewV7()
	s := domain.ScheduledTransaction{
		ID: ids.NewV7(), Status: domain.ScheduledTransactionPosted, ExecuteAt: scheduledAt, Version: 2, TransactionID: transactionID,
		Posting: domain.Posting{LedgerID: ids.NewV7(), Route: &domain.RouteCall{Code: "pix.out", Amount: 300, Accounts: map[string]ids.UUID{"payer": payer}}},
	}

	got := ToScheduledTransaction(s)

	if *got.RouteCode != "pix.out" || *got.Amount != "300" || (*got.Accounts)["payer"].String() != payer.String() || got.RouteVersion != nil || got.Legs != nil {
		t.Fatalf("got %+v", got)
	}
	if got.TransactionID == nil || got.TransactionID.String() != transactionID.String() || got.Failure != nil {
		t.Fatalf("transaction_id %v, failure %v", got.TransactionID, got.Failure)
	}
	s.Posting.Route.Version = 3
	if pinned := ToScheduledTransaction(s); pinned.RouteVersion == nil || *pinned.RouteVersion != 3 {
		t.Fatalf("pinned route_version %v", pinned.RouteVersion)
	}
}

func TestToTransactionCarriesTheScheduledTransaction(t *testing.T) {
	scheduledID := ids.NewV7()
	got := ToTransaction(domain.Transaction{ID: ids.NewV7(), ScheduledTransactionID: scheduledID, Version: 1})
	if got.ScheduledTransactionID == nil || got.ScheduledTransactionID.String() != scheduledID.String() {
		t.Fatalf("scheduled_transaction_id %v", got.ScheduledTransactionID)
	}
	if plain := ToTransaction(domain.Transaction{ID: ids.NewV7(), Version: 1}); plain.ScheduledTransactionID != nil {
		t.Fatal("a transaction posted directly shows scheduled_transaction_id")
	}
}
