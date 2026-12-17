package httpapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	ledgerrest "github.com/kumi-blocks/kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-blocks/kura/internal/ledger/command"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

type fakeScheduler struct {
	got       command.CreateScheduledTransactionInput
	canceled  command.CancelScheduledTransactionInput
	out       command.ScheduledTransactionOutput
	err       error
	cancelErr error
}

func (f *fakeScheduler) Execute(_ context.Context, in command.CreateScheduledTransactionInput) (command.ScheduledTransactionOutput, error) {
	f.got = in
	return f.out, f.err
}

type fakeScheduleCanceler struct{ *fakeScheduler }

func (f fakeScheduleCanceler) Execute(_ context.Context, in command.CancelScheduledTransactionInput) (command.ScheduledTransactionOutput, error) {
	f.canceled = in
	return f.out, f.cancelErr
}

func sendScheduled(t *testing.T, scheduler *fakeScheduler, path, key, body string) *httptest.ResponseRecorder {
	t.Helper()
	logger := slog.New(slog.DiscardHandler)
	router := httpkit.NewRouter(logger, func(next http.Handler) http.Handler { return next }, struct {
		*ScheduledTransactionRoutes
		httpkit.NotServed
	}{ScheduledTransactionRoutes: NewScheduledTransactionRoutes(logger, scheduler, fakeScheduleCanceler{scheduler})})
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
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
	body := `{"ledger_id":"` + ids.NewV7().String() + `","execute_at":"2027-01-05T09:00:00.123456-03:00","external_id":"rent",
		"route_code":"pix.out","amount":"300","accounts":{"payer":"` + payer.String() + `"}}`

	rec := sendScheduled(t, scheduler, "/ledger/v1/scheduled-transactions", "key-1", body)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var got ledgerrest.ScheduledTransaction
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status != ledgerrest.ScheduledTransactionStatusScheduled || got.RouteCode == nil || *got.RouteCode != "pix.out" || got.Legs != nil {
		t.Fatalf("body = %s", rec.Body.String())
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
	leg := `{"account_id":"` + ids.NewV7().String() + `","direction":"credit","amount":"1","asset":"BRL"}`
	ledger := `"ledger_id":"` + ids.NewV7().String() + `"`
	tests := []struct {
		name  string
		key   string
		body  string
		code  string
		field string
	}{
		{"missing key", "", `{` + ledger + `,"execute_at":"2027-01-01T00:00:00Z","legs":[` + leg + `,` + leg + `]}`, "KUMI-0007", ""},
		{"missing execute_at", "k", `{` + ledger + `,"legs":[` + leg + `,` + leg + `]}`, "KUMI-0001", "execute_at"},
		{"noted", "k", `{` + ledger + `,"execute_at":"2027-01-01T00:00:00Z","noted":true,"legs":[` + leg + `,` + leg + `]}`, "KUMI-0001", "noted"},
		{"one leg", "k", `{` + ledger + `,"execute_at":"2027-01-01T00:00:00Z","legs":[` + leg + `]}`, "KUMI-0001", "legs"},
		{"route without amount", "k", `{` + ledger + `,"execute_at":"2027-01-01T00:00:00Z","route_code":"pix.out"}`, "KUMI-0001", "amount"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scheduler := &fakeScheduler{}
			rec := sendScheduled(t, scheduler, "/ledger/v1/scheduled-transactions", tt.key, tt.body)
			problem := readProblem(t, rec)
			if string(problem.Code) != tt.code {
				t.Fatalf("code %s, want %s: %s", problem.Code, tt.code, rec.Body.String())
			}
			if tt.field != "" && (len(problem.Errors) == 0 || problem.Errors[0].Field != tt.field) {
				t.Fatalf("errors %+v, want field %s", problem.Errors, tt.field)
			}
			if scheduler.got.IdempotencyKey != "" {
				t.Fatal("an invalid request reached the command")
			}
		})
	}
}

func TestCancelScheduledTransactionAcceptsAnOptionalKey(t *testing.T) {
	scheduler := &fakeScheduler{out: buildScheduledOutput(domain.ScheduledTransactionCanceled)}
	id := ids.NewV7()

	for _, key := range []string{"", "key-1"} {
		rec := sendScheduled(t, scheduler, "/ledger/v1/scheduled-transactions/"+id.String()+"/cancel", key, "")
		if rec.Code != http.StatusOK || scheduler.canceled.ScheduledTransactionID != id {
			t.Fatalf("key %q: status %d: %s", key, rec.Code, rec.Body.String())
		}
	}
	rec := sendScheduled(t, scheduler, "/ledger/v1/scheduled-transactions/"+id.String()+"/cancel", strings.Repeat("k", 256), "")
	if problem := readProblem(t, rec); problem.Code != "KUMI-0001" {
		t.Fatalf("long key: %s", rec.Body.String())
	}
	rec = sendScheduled(t, scheduler, "/ledger/v1/scheduled-transactions/nope/cancel", "", "")
	if problem := readProblem(t, rec); problem.Code != "KUMI-0001" {
		t.Fatalf("bad id: %s", rec.Body.String())
	}
}

func TestCancelScheduledTransactionAnswersNotPending(t *testing.T) {
	id := ids.NewV7()
	scheduler := &fakeScheduler{cancelErr: errs.Newf(domain.ErrScheduledTransactionNotPending, "Scheduled transaction %s is posted.", id)}

	rec := sendScheduled(t, scheduler, "/ledger/v1/scheduled-transactions/"+id.String()+"/cancel", "", "")

	if problem := readProblem(t, rec); rec.Code != http.StatusConflict || problem.Code != "KURA-0024" {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
}
