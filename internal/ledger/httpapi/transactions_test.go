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

type fakeCreator struct {
	got command.CreateTransactionInput
	out command.CreateTransactionOutput
	err error
}

func (f *fakeCreator) Execute(_ context.Context, in command.CreateTransactionInput) (command.CreateTransactionOutput, error) {
	f.got = in
	return f.out, f.err
}

func postTransaction(t *testing.T, creator *fakeCreator, key, body string) *httptest.ResponseRecorder {
	t.Helper()
	logger := slog.New(slog.DiscardHandler)
	router := httpkit.NewRouter(logger, func(next http.Handler) http.Handler { return next }, struct {
		*TransactionRoutes
		httpkit.NotServed
	}{TransactionRoutes: NewTransactionRoutes(logger, creator, nil)})
	req := httptest.NewRequest(http.MethodPost, "/ledger/v1/transactions", strings.NewReader(body))
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func readProblem(t *testing.T, rec *httptest.ResponseRecorder) errs.Problem {
	t.Helper()
	var problem errs.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
		t.Fatalf("decode problem %q: %v", rec.Body.String(), err)
	}
	return problem
}

func buildBody(ledgerID ids.UUID, legs string) string {
	return `{"ledger_id":"` + ledgerID.String() + `","external_id":"order-1","legs":[` + legs + `]}`
}

func TestCreateTransactionReturnsCreatedTransaction(t *testing.T) {
	ledgerID, from, to := ids.NewV7(), ids.NewV7(), ids.NewV7()
	creator := &fakeCreator{out: command.CreateTransactionOutput{Transaction: domain.Transaction{
		ID: ids.NewV7(), LedgerID: ledgerID, Type: domain.TransactionTypePosting, Version: 1,
		CreatedAt: time.Date(2026, 12, 13, 18, 55, 54, 79_000_000, time.UTC),
		Entries: []domain.Entry{{ID: ids.NewV7(), AccountID: from, Kind: domain.EntryKindPrincipal, Direction: domain.DirectionDebit,
			Amount: 50000, Asset: "BRL", BalanceKey: "default", BalanceBefore: 200000, BalanceAfter: 150000, Version: 6}},
	}}}
	body := buildBody(ledgerID, `{"account_id":"`+from.String()+`","direction":"debit","amount":"50000","asset":"BRL"},
		{"account_id":"`+to.String()+`","direction":"credit","amount":"50000","asset":"BRL","balance_key":"cash"}`)

	rec := postTransaction(t, creator, "key-1", body)
	if rec.Code != http.StatusCreated || rec.Header().Get("Idempotent-Replayed") != "" {
		t.Fatalf("status %d replayed %q: %s", rec.Code, rec.Header().Get("Idempotent-Replayed"), rec.Body.String())
	}
	var got ledgerrest.Transaction
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if *got.Entries[0].BalanceAfter != "150000" || got.Entries[0].Amount != "50000" || got.Version != 1 {
		t.Fatalf("unexpected body: %s", rec.Body.String())
	}
	in := creator.got
	if in.IdempotencyKey != "key-1" || in.Posting.ExternalID != "order-1" || in.Posting.Legs[0].BalanceKey != domain.DefaultBalanceKey ||
		in.Posting.Legs[1].BalanceKey != "cash" || in.Posting.Legs[1].Amount != 50000 {
		t.Fatalf("unexpected input: %+v", in)
	}
}

func TestCreateTransactionMarksReplays(t *testing.T) {
	creator := &fakeCreator{out: command.CreateTransactionOutput{Replayed: true}, err: errs.New(domain.ErrInsufficientFunds, "")}
	body := buildBody(ids.NewV7(), `{"account_id":"`+ids.NewV7().String()+`","direction":"debit","amount":"1","asset":"BRL"},
		{"account_id":"`+ids.NewV7().String()+`","direction":"credit","amount":"1","asset":"BRL"}`)

	rec := postTransaction(t, creator, "key-1", body)
	if rec.Code != http.StatusUnprocessableEntity || rec.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatalf("status %d replayed %q", rec.Code, rec.Header().Get("Idempotent-Replayed"))
	}
	if readProblem(t, rec).Code != "KURA-0001" {
		t.Fatalf("unexpected problem: %s", rec.Body.String())
	}
}

func TestCreateTransactionRejectsInvalidRequests(t *testing.T) {
	account := ids.NewV7().String()
	valid := `{"account_id":"` + account + `","direction":"credit","amount":"1","asset":"BRL"}`
	tests := []struct {
		name  string
		key   string
		body  string
		code  string
		field string
	}{
		{"missing key", "", buildBody(ids.NewV7(), valid+","+valid), "KUMI-0007", ""},
		{"long key", strings.Repeat("k", 256), buildBody(ids.NewV7(), valid+","+valid), "KUMI-0001", "Idempotency-Key"},
		{"one leg", "k", buildBody(ids.NewV7(), valid), "KUMI-0001", "legs"},
		{"bad amount", "k", buildBody(ids.NewV7(), valid+`,{"account_id":"`+account+`","direction":"debit","amount":"-1","asset":"BRL"}`), "KUMI-0001", "legs[1].amount"},
		{"bad direction", "k", buildBody(ids.NewV7(), valid+`,{"account_id":"`+account+`","direction":"up","amount":"1","asset":"BRL"}`), "KUMI-0001", "legs[1].direction"},
		{"bad asset", "k", buildBody(ids.NewV7(), valid+`,{"account_id":"`+account+`","direction":"debit","amount":"1","asset":"brl"}`), "KUMI-0001", "legs[1].asset"},
		{"bad balance key", "k", buildBody(ids.NewV7(), valid+`,{"account_id":"`+account+`","direction":"debit","amount":"1","asset":"BRL","balance_key":"A B"}`), "KUMI-0001", "legs[1].balance_key"},
		{"unknown field", "k", `{"ledger_id":"` + ids.NewV7().String() + `","tenant":"x","legs":[` + valid + "," + valid + `]}`, "KUMI-0001", "tenant"},
		{"missing ledger", "k", `{"legs":[` + valid + "," + valid + `]}`, "KUMI-0001", "ledger_id"},
		{"overflow", "k", buildBody(ids.NewV7(), valid+`,{"account_id":"`+account+`","direction":"debit","amount":"9223372036854775808","asset":"BRL"}`), "KURA-0013", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := postTransaction(t, &fakeCreator{}, tt.key, tt.body)
			problem := readProblem(t, rec)
			if string(problem.Code) != tt.code {
				t.Fatalf("code %s, want %s: %s", problem.Code, tt.code, rec.Body.String())
			}
			if tt.field != "" && (len(problem.Errors) == 0 || problem.Errors[0].Field != tt.field) {
				t.Fatalf("errors %+v, want field %s", problem.Errors, tt.field)
			}
		})
	}
}

func TestCreateTransactionReadsGroupAndNoted(t *testing.T) {
	ledgerID, groupID := ids.NewV7(), ids.NewV7()
	creator := &fakeCreator{}
	legs := `{"account_id":"` + ids.NewV7().String() + `","direction":"debit","amount":"1","asset":"BRL"},
		{"account_id":"` + ids.NewV7().String() + `","direction":"credit","amount":"1","asset":"BRL"}`
	body := `{"ledger_id":"` + ledgerID.String() + `","group_id":"` + groupID.String() + `","noted":true,"legs":[` + legs + `]}`
	postTransaction(t, creator, "k", body)
	if creator.got.Posting.GroupID != groupID || !creator.got.Posting.Noted {
		t.Fatalf("posting = %+v", creator.got.Posting)
	}
}

func TestNotedEntriesHaveNoBalanceFields(t *testing.T) {
	creator := &fakeCreator{out: command.CreateTransactionOutput{Transaction: domain.Transaction{
		ID: ids.NewV7(), LedgerID: ids.NewV7(), Type: domain.TransactionTypeNoted, Version: 1,
		Entries: []domain.Entry{{ID: ids.NewV7(), AccountID: ids.NewV7(), Kind: domain.EntryKindPrincipal, Direction: domain.DirectionDebit, Amount: 1, Asset: "BRL", BalanceKey: "default"}},
	}}}
	rec := postTransaction(t, creator, "k", buildBody(ids.NewV7(), `{"account_id":"`+ids.NewV7().String()+`","direction":"debit","amount":"1","asset":"BRL"},
		{"account_id":"`+ids.NewV7().String()+`","direction":"credit","amount":"1","asset":"BRL"}`))
	if strings.Contains(rec.Body.String(), "balance_before") || !strings.Contains(rec.Body.String(), `"type":"noted"`) {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestCreateTransactionReadsRouteCall(t *testing.T) {
	ledgerID, payer := ids.NewV7(), ids.NewV7()
	creator := &fakeCreator{}
	body := `{"ledger_id":"` + ledgerID.String() + `","route_code":"pix.out","route_version":2,"amount":"1500","accounts":{"payer":"` + payer.String() + `"}}`
	rec := postTransaction(t, creator, "k", body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	call := creator.got.Posting.Route
	if call == nil || call.Code != "pix.out" || call.Version != 2 || call.Amount != 1500 || call.Accounts["payer"] != payer || creator.got.Posting.Legs != nil {
		t.Fatalf("posting = %+v", creator.got.Posting)
	}
}

func TestCreateTransactionRejectsInvalidRouteCalls(t *testing.T) {
	ledger := `"ledger_id":"` + ids.NewV7().String() + `"`
	leg := `{"account_id":"` + ids.NewV7().String() + `","direction":"credit","amount":"1","asset":"BRL"}`
	tests := []struct {
		name  string
		body  string
		field string
	}{
		{"legs with route", `{` + ledger + `,"route_code":"pix.out","amount":"1","legs":[` + leg + `,` + leg + `]}`, "legs"},
		{"route without amount", `{` + ledger + `,"route_code":"pix.out"}`, "amount"},
		{"bad route code", `{` + ledger + `,"route_code":"Pix","amount":"1"}`, "route_code"},
		{"bad route version", `{` + ledger + `,"route_code":"pix.out","route_version":0,"amount":"1"}`, "route_version"},
		{"bad account parameter", `{` + ledger + `,"route_code":"pix.out","amount":"1","accounts":{"Payer":"` + ids.NewV7().String() + `"}}`, "accounts.Payer"},
		{"amount without route", `{` + ledger + `,"amount":"1","legs":[` + leg + `,` + leg + `]}`, "amount"},
		{"accounts without route", `{` + ledger + `,"accounts":{},"legs":[` + leg + `,` + leg + `]}`, "accounts"},
		{"no legs and no route", `{` + ledger + `}`, "legs"},
		{"asset with route", `{` + ledger + `,"route_code":"pix.out","amount":"1","asset":"BRL"}`, "asset"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := postTransaction(t, &fakeCreator{}, "k", tt.body)
			problem := readProblem(t, rec)
			if problem.Code != "KUMI-0001" || len(problem.Errors) == 0 || problem.Errors[0].Field != tt.field {
				t.Fatalf("problem %+v, want field %s", problem, tt.field)
			}
		})
	}
}

func TestCreateTransactionRefusesTemplateFieldsWithRoute(t *testing.T) {
	ledger := `"ledger_id":"` + ids.NewV7().String() + `"`
	leg := `{"account_id":"` + ids.NewV7().String() + `","direction":"credit","amount":"1","asset":"BRL"}`
	tests := []struct {
		name    string
		body    string
		field   string
		message string
	}{
		{"asset with route", `{` + ledger + `,"route_code":"pix.out","amount":"1","asset":"BRL"}`, "asset", "comes from the route template; do not send it with route_code"},
		{"legs with route", `{` + ledger + `,"route_code":"pix.out","amount":"1","legs":[` + leg + `,` + leg + `]}`, "legs", "comes from the route template; do not send it with route_code"},
		{"asset without route", `{` + ledger + `,"asset":"BRL","legs":[` + leg + `,` + leg + `]}`, "asset", "is not a known field"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			creator := &fakeCreator{}
			rec := postTransaction(t, creator, "k", tt.body)
			problem := readProblem(t, rec)
			if rec.Code != http.StatusBadRequest || problem.Code != "KUMI-0001" {
				t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
			}
			want := errs.FieldError{Field: tt.field, Code: "KUMI-0010", Message: tt.message}
			if len(problem.Errors) != 1 || problem.Errors[0] != want {
				t.Fatalf("errors %+v, want %+v", problem.Errors, want)
			}
			if creator.got.Posting.Route != nil || creator.got.Posting.Legs != nil {
				t.Fatalf("creator called with %+v", creator.got.Posting)
			}
		})
	}
}

func TestCreateTransactionByRouteExposesEntryAssets(t *testing.T) {
	ledgerID := ids.NewV7()
	creator := &fakeCreator{out: command.CreateTransactionOutput{Transaction: domain.Transaction{
		ID: ids.NewV7(), LedgerID: ledgerID, Type: domain.TransactionTypePosting, RouteCode: "pix.out", RouteVersion: 1, Version: 1,
		Entries: []domain.Entry{
			{ID: ids.NewV7(), AccountID: ids.NewV7(), Kind: domain.EntryKindPrincipal, Direction: domain.DirectionDebit, Amount: 1500, Asset: "BRL", BalanceKey: "default"},
			{ID: ids.NewV7(), AccountID: ids.NewV7(), Kind: domain.EntryKindPrincipal, Direction: domain.DirectionCredit, Amount: 1500, Asset: "BRL", BalanceKey: "default"},
		},
	}}}
	body := `{"ledger_id":"` + ledgerID.String() + `","route_code":"pix.out","amount":"1500","accounts":{"payer":"` + ids.NewV7().String() + `"}}`
	rec := postTransaction(t, creator, "k", body)
	var got ledgerrest.Transaction
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if len(got.Entries) != 2 {
		t.Fatalf("entries = %+v", got.Entries)
	}
	for _, entry := range got.Entries {
		if entry.Asset != "BRL" {
			t.Fatalf("entry asset = %q", entry.Asset)
		}
	}
}
