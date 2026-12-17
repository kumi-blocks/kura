package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/kura/internal/ledger/command"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/kura/internal/platform/contractkit"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

type fakeCreator struct {
	got    command.CreateTransactionInput
	called bool
	out    command.CreateTransactionOutput
	err    error
}

func (f *fakeCreator) Execute(_ context.Context, in command.CreateTransactionInput) (command.CreateTransactionOutput, error) {
	f.got, f.called = in, true
	return f.out, f.err
}

func newTransactionRoutes(creator *fakeCreator) *TransactionRoutes {
	return NewTransactionRoutes(slog.New(slog.DiscardHandler), creator, nil)
}

func buildLegInput(account ids.UUID, direction, amount string) apitypes.Leg {
	return apitypes.Leg{AccountId: contractkit.ToID(account), Direction: apitypes.Direction(direction), Amount: amount, Asset: "BRL"}
}

func buildLegsRequest(legs ...apitypes.Leg) apitypes.CreateTransactionRequest {
	return apitypes.CreateTransactionRequest{LedgerId: contractkit.ToID(ids.NewV7()), Legs: &legs}
}

func buildRouteRequest() apitypes.CreateTransactionRequest {
	code, amount := "pix.out", "1"
	return apitypes.CreateTransactionRequest{LedgerId: contractkit.ToID(ids.NewV7()), RouteCode: &code, Amount: &amount}
}

func requireFieldError(t *testing.T, err error, field, message string) {
	t.Helper()
	kerr, ok := errs.As(err)
	if !ok || kerr.Definition().Code != errs.ValidationFailed.Code {
		t.Fatalf("error %v, want %s", err, errs.ValidationFailed.Code)
	}
	fields := errs.ToProblem(err, "", "").Errors
	if len(fields) == 0 || fields[0].Field != field || (message != "" && fields[0].Message != message) {
		t.Fatalf("errors %+v, want field %s %q", fields, field, message)
	}
}

func serveAPI(routes ...httpkit.Registrar) http.Handler {
	mux := http.NewServeMux()
	httpkit.NewAPI(mux, routes...)
	return mux
}

func sendJSON(t *testing.T, handler http.Handler, path, key, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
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

func TestCreateTransactionReturnsCreatedTransaction(t *testing.T) {
	ledgerID, from, to := ids.NewV7(), ids.NewV7(), ids.NewV7()
	creator := &fakeCreator{out: command.CreateTransactionOutput{Transaction: domain.Transaction{
		ID: ids.NewV7(), LedgerID: ledgerID, Type: domain.TransactionTypePosting, Version: 1,
		CreatedAt: time.Date(2026, 12, 13, 18, 55, 54, 79_000_000, time.UTC),
		Entries: []domain.Entry{{ID: ids.NewV7(), AccountID: from, Kind: domain.EntryKindPrincipal, Direction: domain.DirectionDebit,
			Amount: 50000, Asset: "BRL", BalanceKey: "default", BalanceBefore: 200000, BalanceAfter: 150000, Version: 6}},
	}}}
	cash, externalID := "cash", "order-1"
	credit := buildLegInput(to, "credit", "50000")
	credit.BalanceKey = &cash
	body := buildLegsRequest(buildLegInput(from, "debit", "50000"), credit)
	body.LedgerId, body.ExternalId = contractkit.ToID(ledgerID), &externalID

	out, err := newTransactionRoutes(creator).createTransaction(context.Background(), &createTransactionInput{IdempotencyKey: "key-1", Body: body})
	if err != nil {
		t.Fatal(err)
	}
	if out.IdempotentReplayed != nil {
		t.Fatalf("replayed = %v on a first answer", *out.IdempotentReplayed)
	}
	if *out.Body.Entries[0].BalanceAfter != "150000" || out.Body.Entries[0].Amount != "50000" || out.Body.Version != 1 {
		t.Fatalf("unexpected body: %+v", out.Body)
	}
	in := creator.got
	if in.IdempotencyKey != "key-1" || in.Posting.ExternalID != "order-1" || in.Posting.LedgerID != ledgerID ||
		in.Posting.Legs[0].BalanceKey != domain.DefaultBalanceKey || in.Posting.Legs[1].BalanceKey != "cash" ||
		in.Posting.Legs[1].Amount != 50000 || in.Posting.Legs[1].Direction != domain.DirectionCredit {
		t.Fatalf("unexpected input: %+v", in)
	}
}

func TestCreateTransactionMarksReplays(t *testing.T) {
	body := buildLegsRequest(buildLegInput(ids.NewV7(), "debit", "1"), buildLegInput(ids.NewV7(), "credit", "1"))
	creator := &fakeCreator{out: command.CreateTransactionOutput{Replayed: true}}

	out, err := newTransactionRoutes(creator).createTransaction(context.Background(), &createTransactionInput{IdempotencyKey: "k", Body: body})
	if err != nil || out.IdempotentReplayed == nil || !*out.IdempotentReplayed {
		t.Fatalf("out %+v err %v, want a replay", out, err)
	}

	creator.err = errs.New(domain.ErrInsufficientFunds, "")
	_, err = newTransactionRoutes(creator).createTransaction(context.Background(), &createTransactionInput{IdempotencyKey: "k", Body: body})
	var withHeaders huma.HeadersError
	if !errors.As(err, &withHeaders) || withHeaders.GetHeaders().Get("Idempotent-Replayed") != "true" || !errs.HasCode(err, domain.ErrInsufficientFunds) {
		t.Fatalf("err = %v, want a replayed KURA-0001", err)
	}
}

func TestCreateTransactionAnswersReplayedRefusalsWithTheHeader(t *testing.T) {
	creator := &fakeCreator{out: command.CreateTransactionOutput{Replayed: true}, err: errs.New(domain.ErrInsufficientFunds, "")}
	leg := `{"account_id":"` + ids.NewV7().String() + `","direction":"credit","amount":"1","asset":"BRL"}`
	body := `{"ledger_id":"` + ids.NewV7().String() + `","legs":[` + leg + `,` + leg + `]}`

	rec := sendJSON(t, serveAPI(newTransactionRoutes(creator)), "/kura/v1/transactions", "k", body)

	if rec.Code != http.StatusUnprocessableEntity || rec.Header().Get("Idempotent-Replayed") != "true" || readProblem(t, rec).Code != "KURA-0001" {
		t.Fatalf("status %d replayed %q: %s", rec.Code, rec.Header().Get("Idempotent-Replayed"), rec.Body.String())
	}
}

func TestCreateTransactionRejectsInvalidRequests(t *testing.T) {
	version, accounts := int64(2), apitypes.AccountsByParam{"Payer": contractkit.ToID(ids.NewV7())}
	valid := buildLegInput(ids.NewV7(), "credit", "1")
	tests := []struct {
		name    string
		body    func() apitypes.CreateTransactionRequest
		field   string
		message string
	}{
		{"no legs and no route", func() apitypes.CreateTransactionRequest {
			return apitypes.CreateTransactionRequest{LedgerId: contractkit.ToID(ids.NewV7())}
		}, "body.legs", "must have between 2 and 100 items"},
		{"amount without route", func() apitypes.CreateTransactionRequest {
			body := buildLegsRequest(valid, valid)
			amount := "1"
			body.Amount = &amount
			return body
		}, "body.amount", "is only allowed with route_code"},
		{"accounts without route", func() apitypes.CreateTransactionRequest {
			body := buildLegsRequest(valid, valid)
			body.Accounts = &apitypes.AccountsByParam{}
			return body
		}, "body.accounts", "is only allowed with route_code"},
		{"route version without route", func() apitypes.CreateTransactionRequest {
			body := buildLegsRequest(valid, valid)
			body.RouteVersion = &version
			return body
		}, "body.route_version", "is only allowed with route_code"},
		{"legs with route", func() apitypes.CreateTransactionRequest {
			body := buildRouteRequest()
			body.Legs = &[]apitypes.Leg{valid, valid}
			return body
		}, "body.legs", fromRouteTemplate},
		{"route without amount", func() apitypes.CreateTransactionRequest {
			body := buildRouteRequest()
			body.Amount = nil
			return body
		}, "body.amount", "is required with route_code"},
		{"bad account parameter", func() apitypes.CreateTransactionRequest {
			body := buildRouteRequest()
			body.Accounts = &accounts
			return body
		}, "body.accounts.Payer", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			creator := &fakeCreator{}
			_, err := newTransactionRoutes(creator).createTransaction(context.Background(), &createTransactionInput{IdempotencyKey: "k", Body: tt.body()})
			requireFieldError(t, err, tt.field, tt.message)
			if creator.called {
				t.Fatal("an invalid request reached the command")
			}
		})
	}
}

func TestCreateTransactionRefusesAmountsBeyondInt64(t *testing.T) {
	body := buildLegsRequest(buildLegInput(ids.NewV7(), "credit", "1"), buildLegInput(ids.NewV7(), "debit", "9223372036854775808"))
	creator := &fakeCreator{}

	_, err := newTransactionRoutes(creator).createTransaction(context.Background(), &createTransactionInput{IdempotencyKey: "k", Body: body})

	if !errs.HasCode(err, domain.ErrAmountOverflow) || creator.called {
		t.Fatalf("err = %v, want KURA-0013", err)
	}
}

func TestCreateTransactionRefusesAssetOutsideTheSchema(t *testing.T) {
	ledger := `"ledger_id":"` + ids.NewV7().String() + `"`
	leg := `{"account_id":"` + ids.NewV7().String() + `","direction":"credit","amount":"1","asset":"BRL"}`
	for name, body := range map[string]string{
		"asset with route":    `{` + ledger + `,"route_code":"pix.out","amount":"1","asset":"BRL"}`,
		"asset without route": `{` + ledger + `,"asset":"BRL","legs":[` + leg + `,` + leg + `]}`,
	} {
		t.Run(name, func(t *testing.T) {
			creator := &fakeCreator{}
			rec := sendJSON(t, serveAPI(newTransactionRoutes(creator)), "/kura/v1/transactions", "k", body)
			problem := readProblem(t, rec)
			if rec.Code != http.StatusBadRequest || problem.Code != errs.ValidationFailed.Code || creator.called {
				t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
			}
			if len(problem.Errors) != 1 || problem.Errors[0].Field != "body.asset" || problem.Errors[0].Code != errs.InvalidField.Code {
				t.Fatalf("errors %+v, want body.asset", problem.Errors)
			}
		})
	}
}

func TestCreateTransactionReadsGroupAndNoted(t *testing.T) {
	groupID, noted := ids.NewV7(), true
	body := buildLegsRequest(buildLegInput(ids.NewV7(), "debit", "1"), buildLegInput(ids.NewV7(), "credit", "1"))
	group := contractkit.ToID(groupID)
	body.GroupId, body.Noted = &group, &noted
	creator := &fakeCreator{}

	if _, err := newTransactionRoutes(creator).createTransaction(context.Background(), &createTransactionInput{IdempotencyKey: "k", Body: body}); err != nil {
		t.Fatal(err)
	}
	if creator.got.Posting.GroupID != groupID || !creator.got.Posting.Noted {
		t.Fatalf("posting = %+v", creator.got.Posting)
	}
}

func TestNotedEntriesHaveNoBalanceFields(t *testing.T) {
	creator := &fakeCreator{out: command.CreateTransactionOutput{Transaction: domain.Transaction{
		ID: ids.NewV7(), LedgerID: ids.NewV7(), Type: domain.TransactionTypeNoted, Version: 1,
		Entries: []domain.Entry{{ID: ids.NewV7(), AccountID: ids.NewV7(), Kind: domain.EntryKindPrincipal, Direction: domain.DirectionDebit, Amount: 1, Asset: "BRL", BalanceKey: "default"}},
	}}}
	body := buildLegsRequest(buildLegInput(ids.NewV7(), "debit", "1"), buildLegInput(ids.NewV7(), "credit", "1"))

	out, err := newTransactionRoutes(creator).createTransaction(context.Background(), &createTransactionInput{IdempotencyKey: "k", Body: body})
	if err != nil {
		t.Fatal(err)
	}
	if out.Body.Type != apitypes.Noted || out.Body.Entries[0].BalanceBefore != nil || out.Body.Entries[0].BalanceAfter != nil {
		t.Fatalf("body = %+v", out.Body)
	}
}

func TestCreateTransactionReadsRouteCall(t *testing.T) {
	payer, version, amount := ids.NewV7(), int64(2), "1500"
	body := buildRouteRequest()
	body.RouteVersion, body.Amount = &version, &amount
	body.Accounts = &apitypes.AccountsByParam{"payer": contractkit.ToID(payer)}
	creator := &fakeCreator{}

	if _, err := newTransactionRoutes(creator).createTransaction(context.Background(), &createTransactionInput{IdempotencyKey: "k", Body: body}); err != nil {
		t.Fatal(err)
	}
	call := creator.got.Posting.Route
	if call == nil || call.Code != "pix.out" || call.Version != 2 || call.Amount != 1500 || call.Accounts["payer"] != payer || creator.got.Posting.Legs != nil {
		t.Fatalf("posting = %+v", creator.got.Posting)
	}
}

func TestCreateTransactionByRouteExposesEntryAssets(t *testing.T) {
	creator := &fakeCreator{out: command.CreateTransactionOutput{Transaction: domain.Transaction{
		ID: ids.NewV7(), LedgerID: ids.NewV7(), Type: domain.TransactionTypePosting, RouteCode: "pix.out", RouteVersion: 1, Version: 1,
		Entries: []domain.Entry{
			{ID: ids.NewV7(), AccountID: ids.NewV7(), Kind: domain.EntryKindPrincipal, Direction: domain.DirectionDebit, Amount: 1500, Asset: "BRL", BalanceKey: "default"},
			{ID: ids.NewV7(), AccountID: ids.NewV7(), Kind: domain.EntryKindPrincipal, Direction: domain.DirectionCredit, Amount: 1500, Asset: "BRL", BalanceKey: "default"},
		},
	}}}

	out, err := newTransactionRoutes(creator).createTransaction(context.Background(), &createTransactionInput{IdempotencyKey: "k", Body: buildRouteRequest()})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Body.Entries) != 2 {
		t.Fatalf("entries = %+v", out.Body.Entries)
	}
	for _, entry := range out.Body.Entries {
		if entry.Asset != "BRL" {
			t.Fatalf("entry asset = %q", entry.Asset)
		}
	}
}
