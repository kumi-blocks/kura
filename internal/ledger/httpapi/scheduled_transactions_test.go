package httpapi

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/kura/internal/ledger/command"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/kura/internal/platform/contractkit"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

type fakeScheduler struct {
	got       command.CreateScheduledTransactionInput
	called    bool
	canceled  command.CancelScheduledTransactionInput
	out       command.ScheduledTransactionOutput
	err       error
	cancelErr error
}

func (f *fakeScheduler) Execute(_ context.Context, in command.CreateScheduledTransactionInput) (command.ScheduledTransactionOutput, error) {
	f.got, f.called = in, true
	return f.out, f.err
}

type fakeScheduleCanceler struct{ *fakeScheduler }

func (f fakeScheduleCanceler) Execute(_ context.Context, in command.CancelScheduledTransactionInput) (command.ScheduledTransactionOutput, error) {
	f.canceled = in
	return f.out, f.cancelErr
}

func newScheduledRoutes(scheduler *fakeScheduler) *ScheduledTransactionRoutes {
	return NewScheduledTransactionRoutes(slog.New(slog.DiscardHandler), scheduler, fakeScheduleCanceler{scheduler})
}

func buildScheduledOutput(status domain.ScheduledTransactionStatus) command.ScheduledTransactionOutput {
	return command.ScheduledTransactionOutput{ScheduledTransaction: domain.ScheduledTransaction{
		ID: ids.NewV7(), Status: status, ExecuteAt: time.Date(2027, 1, 5, 12, 0, 0, 0, time.UTC), Version: 1,
		CreatedAt: time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC),
		Posting:   domain.Posting{LedgerID: ids.NewV7(), Route: &domain.RouteCall{Code: "pix.out", Amount: 300}},
	}}
}

func TestCreateScheduledTransactionReturnsTheScheduledTransaction(t *testing.T) {
	scheduler := &fakeScheduler{out: buildScheduledOutput(domain.ScheduledTransactionScheduled)}
	payer := ids.NewV7()
	code, amount, externalID := "pix.out", "300", "rent"
	body := apitypes.CreateScheduledTransactionRequest{
		LedgerId: contractkit.ToID(ids.NewV7()), ExternalId: &externalID, RouteCode: &code, Amount: &amount,
		ExecuteAt: time.Date(2027, 1, 5, 9, 0, 0, 123_456_000, time.FixedZone("", -3*3600)),
		Accounts:  &apitypes.AccountsByParam{"payer": contractkit.ToID(payer)},
	}

	out, err := newScheduledRoutes(scheduler).createScheduledTransaction(context.Background(), &createScheduledTransactionInput{IdempotencyKey: "key-1", Body: body})
	if err != nil {
		t.Fatal(err)
	}
	if out.IdempotentReplayed != nil || out.Body.Status != apitypes.ScheduledTransactionStatusScheduled || out.Body.RouteCode == nil ||
		*out.Body.RouteCode != "pix.out" || out.Body.Legs != nil {
		t.Fatalf("output = %+v", out)
	}
	in := scheduler.got
	if in.IdempotencyKey != "key-1" || !in.ExecuteAt.Equal(time.Date(2027, 1, 5, 12, 0, 0, 123_000_000, time.UTC)) || in.ExecuteAt.Location() != time.UTC {
		t.Fatalf("execute_at = %s, want UTC truncated to milliseconds", in.ExecuteAt)
	}
	if in.Posting.Route == nil || in.Posting.Route.Amount != 300 || in.Posting.Route.Accounts["payer"] != payer || in.Posting.ExternalID != "rent" {
		t.Fatalf("posting = %+v", in.Posting)
	}
}

func TestCreateScheduledTransactionRejectsInvalidRequests(t *testing.T) {
	leg := buildLegInput(ids.NewV7(), "credit", "1")
	code := "pix.out"
	tests := []struct {
		name  string
		body  apitypes.CreateScheduledTransactionRequest
		field string
	}{
		{"no legs and no route", apitypes.CreateScheduledTransactionRequest{LedgerId: contractkit.ToID(ids.NewV7())}, "body.legs"},
		{"route without amount", apitypes.CreateScheduledTransactionRequest{LedgerId: contractkit.ToID(ids.NewV7()), RouteCode: &code}, "body.amount"},
		{"legs with route", apitypes.CreateScheduledTransactionRequest{LedgerId: contractkit.ToID(ids.NewV7()), RouteCode: &code, Legs: &[]apitypes.Leg{leg, leg}}, "body.legs"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scheduler := &fakeScheduler{}
			_, err := newScheduledRoutes(scheduler).createScheduledTransaction(context.Background(), &createScheduledTransactionInput{IdempotencyKey: "k", Body: tt.body})
			requireFieldError(t, err, tt.field, "")
			if scheduler.called {
				t.Fatal("an invalid request reached the command")
			}
		})
	}
}

func TestCancelScheduledTransactionAcceptsAnOptionalKey(t *testing.T) {
	scheduler := &fakeScheduler{out: buildScheduledOutput(domain.ScheduledTransactionCanceled)}
	id := ids.NewV7()
	routes := newScheduledRoutes(scheduler)

	for _, key := range []string{"", "key-1"} {
		out, err := routes.cancelScheduledTransaction(context.Background(), &cancelScheduledTransactionInput{ScheduledTransactionID: id, IdempotencyKey: key})
		if err != nil || out.Body.Status != apitypes.ScheduledTransactionStatusCanceled {
			t.Fatalf("key %q: out %+v err %v", key, out, err)
		}
		if scheduler.canceled.ScheduledTransactionID != id || scheduler.canceled.IdempotencyKey != key {
			t.Fatalf("key %q: canceled %+v", key, scheduler.canceled)
		}
	}
}

func TestCancelScheduledTransactionAnswersNotPending(t *testing.T) {
	id := ids.NewV7()
	scheduler := &fakeScheduler{cancelErr: errs.Newf(domain.ErrScheduledTransactionNotPending, "Scheduled transaction %s is posted.", id)}

	_, err := newScheduledRoutes(scheduler).cancelScheduledTransaction(context.Background(), &cancelScheduledTransactionInput{ScheduledTransactionID: id})

	if !errs.HasCode(err, domain.ErrScheduledTransactionNotPending) {
		t.Fatalf("err = %v, want KURA-0024", err)
	}
}
