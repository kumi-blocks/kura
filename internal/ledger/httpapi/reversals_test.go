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

type fakeReverser struct {
	got command.ReverseTransactionInput
	out command.CreateTransactionOutput
	err error
}

func (f *fakeReverser) Execute(_ context.Context, in command.ReverseTransactionInput) (command.CreateTransactionOutput, error) {
	f.got = in
	return f.out, f.err
}

func postReversal(t *testing.T, reverser *fakeReverser, key, id, body string) *httptest.ResponseRecorder {
	t.Helper()
	logger := slog.New(slog.DiscardHandler)
	router := httpkit.NewRouter(logger, func(next http.Handler) http.Handler { return next }, struct {
		*ReversalRoutes
		httpkit.NotServed
	}{ReversalRoutes: NewReversalRoutes(logger, reverser)})
	req := httptest.NewRequest(http.MethodPost, "/ledger/v1/transactions/"+id+"/reversal", strings.NewReader(body))
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestReverseTransactionReturnsLinkedReversal(t *testing.T) {
	originalID := ids.NewV7()
	reverser := &fakeReverser{out: command.CreateTransactionOutput{Transaction: domain.Transaction{
		ID: ids.NewV7(), LedgerID: ids.NewV7(), Type: domain.TransactionTypeReversal, ReversalOf: originalID, Version: 1,
		CreatedAt: time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC),
	}}}

	rec := postReversal(t, reverser, "key-1", originalID.String(), `{"description":"Customer refund","external_id":"refund-1"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var got ledgerrest.Transaction
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Type != ledgerrest.Reversal || got.ReversalOf == nil || ids.UUID(*got.ReversalOf) != originalID {
		t.Fatalf("unexpected body: %s", rec.Body.String())
	}
	in := reverser.got
	if in.IdempotencyKey != "key-1" || in.Request.TransactionID != originalID || in.Request.Description != "Customer refund" || in.Request.ExternalID != "refund-1" {
		t.Fatalf("unexpected input: %+v", in)
	}
}

func TestReverseTransactionMapsRefusals(t *testing.T) {
	reverser := &fakeReverser{out: command.CreateTransactionOutput{Replayed: true}, err: errs.New(domain.ErrTransactionAlreadyReversed, "")}
	rec := postReversal(t, reverser, "key-1", ids.NewV7().String(), `{}`)
	if rec.Code != http.StatusConflict || rec.Header().Get("Idempotent-Replayed") != "true" || readProblem(t, rec).Code != "KURA-0006" {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
}

func TestReverseTransactionRejectsInvalidRequests(t *testing.T) {
	tests := []struct {
		name, key, id, body, code string
	}{
		{"missing key", "", ids.NewV7().String(), `{}`, "KUMI-0007"},
		{"bad id", "k", "nope", `{}`, "KUMI-0001"},
		{"not an object", "k", ids.NewV7().String(), `[]`, "KUMI-0001"},
		{"empty external id", "k", ids.NewV7().String(), `{"external_id":""}`, "KUMI-0001"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := postReversal(t, &fakeReverser{}, tt.key, tt.id, tt.body)
			if code := string(readProblem(t, rec).Code); code != tt.code {
				t.Fatalf("code %s, want %s: %s", code, tt.code, rec.Body.String())
			}
		})
	}
}

func TestReverseTransactionReadsPartialLegs(t *testing.T) {
	payer, payee := ids.NewV7(), ids.NewV7()
	reverser := &fakeReverser{}
	body := `{"legs":[{"account_id":"` + payer.String() + `","direction":"debit","amount":"200","asset":"BRL"},
		{"account_id":"` + payee.String() + `","direction":"credit","amount":"200","asset":"BRL","balance_key":"cash"}]}`
	rec := postReversal(t, reverser, "k", ids.NewV7().String(), body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	legs := reverser.got.Request.Legs
	if len(legs) != 2 || legs[0].AccountID != payer || legs[0].Direction != domain.DirectionDebit || legs[0].Amount != 200 ||
		legs[0].BalanceKey != domain.DefaultBalanceKey || legs[1].BalanceKey != "cash" {
		t.Fatalf("legs = %+v", legs)
	}
	for name, bad := range map[string]string{
		"one leg":    `{"legs":[{"account_id":"` + payer.String() + `","direction":"debit","amount":"1","asset":"BRL"}]}`,
		"bad amount": `{"legs":[{"account_id":"` + payer.String() + `","direction":"debit","amount":"0","asset":"BRL"},{"account_id":"` + payee.String() + `","direction":"credit","amount":"1","asset":"BRL"}]}`,
	} {
		if code := readProblem(t, postReversal(t, &fakeReverser{}, "k", ids.NewV7().String(), bad)).Code; code != "KUMI-0001" {
			t.Errorf("%s: code %s", name, code)
		}
	}
}
