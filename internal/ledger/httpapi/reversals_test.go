package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/kura/internal/ledger/command"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/kura/internal/platform/contractkit"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

type fakeReverser struct {
	got    command.ReverseTransactionInput
	called bool
	out    command.CreateTransactionOutput
	err    error
}

func (f *fakeReverser) Execute(_ context.Context, in command.ReverseTransactionInput) (command.CreateTransactionOutput, error) {
	f.got, f.called = in, true
	return f.out, f.err
}

func reverse(reverser *fakeReverser, in *reverseTransactionInput) (*transactionReplayedOutput, error) {
	return NewReversalRoutes(slog.New(slog.DiscardHandler), reverser).reverseTransaction(context.Background(), in)
}

func TestReverseTransactionReturnsLinkedReversal(t *testing.T) {
	originalID := ids.NewV7()
	reverser := &fakeReverser{out: command.CreateTransactionOutput{Transaction: domain.Transaction{
		ID: ids.NewV7(), LedgerID: ids.NewV7(), Type: domain.TransactionTypeReversal, ReversalOf: originalID, Version: 1,
		CreatedAt: time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC),
	}}}
	description, externalID := "Customer refund", "refund-1"

	out, err := reverse(reverser, &reverseTransactionInput{TransactionID: originalID, IdempotencyKey: "key-1",
		Body: apitypes.ReverseTransactionRequest{Description: &description, ExternalId: &externalID}})
	if err != nil {
		t.Fatal(err)
	}
	if out.IdempotentReplayed != nil || out.Body.Type != apitypes.Reversal || out.Body.ReversalOf == nil || contractkit.FromID(*out.Body.ReversalOf) != originalID {
		t.Fatalf("unexpected output: %+v", out)
	}
	in := reverser.got
	if in.IdempotencyKey != "key-1" || in.Request.TransactionID != originalID || in.Request.Description != "Customer refund" ||
		in.Request.ExternalID != "refund-1" || in.Request.Legs != nil {
		t.Fatalf("unexpected input: %+v", in)
	}
}

func TestReverseTransactionMapsRefusals(t *testing.T) {
	reverser := &fakeReverser{out: command.CreateTransactionOutput{Replayed: true}, err: errs.New(domain.ErrTransactionAlreadyReversed, "")}

	_, err := reverse(reverser, &reverseTransactionInput{TransactionID: ids.NewV7(), IdempotencyKey: "k"})

	var withHeaders huma.HeadersError
	if !errors.As(err, &withHeaders) || withHeaders.GetHeaders().Get("Idempotent-Replayed") != "true" || !errs.HasCode(err, domain.ErrTransactionAlreadyReversed) {
		t.Fatalf("err = %v, want a replayed KURA-0006", err)
	}
}

func TestReverseTransactionReadsPartialLegs(t *testing.T) {
	payer, payee, cash := ids.NewV7(), ids.NewV7(), "cash"
	legs := []apitypes.ReversalLeg{
		{AccountId: contractkit.ToID(payer), Direction: "debit", Amount: "200", Asset: "BRL"},
		{AccountId: contractkit.ToID(payee), Direction: "credit", Amount: "200", Asset: "BRL", BalanceKey: &cash},
	}
	reverser := &fakeReverser{}

	if _, err := reverse(reverser, &reverseTransactionInput{TransactionID: ids.NewV7(), IdempotencyKey: "k", Body: apitypes.ReverseTransactionRequest{Legs: &legs}}); err != nil {
		t.Fatal(err)
	}
	got := reverser.got.Request.Legs
	if len(got) != 2 || got[0].AccountID != payer || got[0].Direction != domain.DirectionDebit || got[0].Amount != 200 ||
		got[0].BalanceKey != domain.DefaultBalanceKey || got[1].BalanceKey != "cash" {
		t.Fatalf("legs = %+v", got)
	}
}

func TestReverseTransactionRefusesAmountsBeyondInt64(t *testing.T) {
	legs := []apitypes.ReversalLeg{
		{AccountId: contractkit.ToID(ids.NewV7()), Direction: "debit", Amount: "9223372036854775808", Asset: "BRL"},
		{AccountId: contractkit.ToID(ids.NewV7()), Direction: "credit", Amount: "1", Asset: "BRL"},
	}
	reverser := &fakeReverser{}

	_, err := reverse(reverser, &reverseTransactionInput{TransactionID: ids.NewV7(), IdempotencyKey: "k", Body: apitypes.ReverseTransactionRequest{Legs: &legs}})

	if !errs.HasCode(err, domain.ErrAmountOverflow) || reverser.called {
		t.Fatalf("err = %v, want KURA-0013", err)
	}
}
