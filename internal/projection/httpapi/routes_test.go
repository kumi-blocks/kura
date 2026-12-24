package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kumi-blocks/kura/internal/errcodes"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/page"

	"github.com/kumi-blocks/kura/internal/platform/httpkit"
	"github.com/kumi-blocks/kura/internal/projection/domain"
	"github.com/kumi-blocks/kura/internal/projection/query"
)

var testNow = time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

type stubReadModel struct {
	balance    domain.Balance
	lastAt     *time.Time
	holdFilter domain.HoldFilter
	txFilter   domain.TransactionFilter
}

func (s *stubReadModel) GetTransaction(context.Context, ids.UUID) (domain.Transaction, error) {
	return domain.Transaction{Version: 1, Body: []byte(`{"id":"x"}`)}, nil
}

func (s *stubReadModel) ListTransactions(_ context.Context, filter domain.TransactionFilter, _ page.Request) ([]domain.Transaction, error) {
	s.txFilter = filter
	return []domain.Transaction{{ID: ids.NewV7(), Version: 1, Body: []byte(`{"id":"t"}`)}}, nil
}

func (s *stubReadModel) GetHold(context.Context, ids.UUID) (domain.Hold, error) {
	return domain.Hold{Version: 1, Body: []byte(`{"id":"h"}`)}, nil
}

func (s *stubReadModel) ListHolds(_ context.Context, filter domain.HoldFilter, _ page.Request) ([]domain.Hold, error) {
	s.holdFilter = filter
	return []domain.Hold{{ID: ids.NewV7(), Version: 1, Body: []byte(`{"id":"h"}`)}}, nil
}

func (s *stubReadModel) GetBalance(_ context.Context, ref domain.BalanceRef, at *time.Time) (domain.Balance, error) {
	s.lastAt = at
	balance := s.balance
	balance.BalanceRef = ref
	return balance, nil
}

func (s *stubReadModel) ListBalances(context.Context, ids.UUID, *time.Time, page.Request) ([]domain.Balance, error) {
	return []domain.Balance{s.balance}, nil
}

func (s *stubReadModel) ListStatement(context.Context, domain.StatementFilter, page.Request) ([]domain.StatementEntry, error) {
	return nil, nil
}

func newTestRouter(readModel domain.ReadModel) http.Handler {
	return newRouterWith(readModel, &stubCatalog{})
}

type snapshotReadModel interface {
	domain.CatalogReadModel
	domain.ScheduledTransactionReadModel
}

func newRouterWith(readModel domain.ReadModel, catalog snapshotReadModel) http.Handler {
	logger := slog.New(slog.DiscardHandler)
	routes := NewQueryRoutes(QueryUseCases{
		GetTransaction:            query.NewGetTransaction(readModel),
		ListTransactions:          query.NewListTransactions(readModel),
		GetHold:                   query.NewGetHold(readModel),
		ListHolds:                 query.NewListHolds(readModel),
		GetBalance:                query.NewGetBalance(readModel),
		ListBalances:              query.NewListBalances(readModel),
		GetStatement:              query.NewGetStatement(readModel),
		GetScheduledTransaction:   query.NewGetScheduledTransaction(catalog),
		ListScheduledTransactions: query.NewListScheduledTransactions(catalog),
	}, CatalogUseCases{
		GetLedger:          query.NewGetLedger(catalog),
		ListLedgers:        query.NewListLedgers(catalog),
		GetAsset:           query.NewGetAsset(catalog),
		ListAssets:         query.NewListAssets(catalog),
		GetAccount:         query.NewGetAccount(catalog),
		ListAccounts:       query.NewListAccounts(catalog),
		ListHolderAccounts: query.NewListHolderAccounts(catalog),
		GetRoute:           query.NewGetRoute(catalog),
		ListRoutes:         query.NewListRoutes(catalog),
		GetFeePackage:      query.NewGetFeePackage(catalog),
		GetHolder:          query.NewGetHolder(catalog),
		ListHolders:        query.NewListHolders(catalog),
	}, clock.NewFake(testNow), logger)
	return newTestAPI(routes)
}

func newTestAPI(routes *QueryRoutes) http.Handler {
	mux := http.NewServeMux()
	httpkit.NewAPI(mux, routes)
	return mux
}

func serve(router http.Handler, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func TestBehindProjectionAnswersConflictWithRetryAfter(t *testing.T) {
	router := newTestRouter(&stubReadModel{balance: domain.Balance{Version: 2}})
	rec := serve(router, "/kura/v1/accounts/"+ids.NewV7().String()+"/balances/BRL?min_version=3")
	if rec.Code != http.StatusConflict || rec.Header().Get("Retry-After") != "1" || !strings.Contains(rec.Body.String(), string(errcodes.MinVersionNotReached.Code)) {
		t.Fatalf("status %d, Retry-After %q, body %s", rec.Code, rec.Header().Get("Retry-After"), rec.Body)
	}
}

func TestGetBalanceReadsAt(t *testing.T) {
	readModel := &stubReadModel{balance: domain.Balance{Version: 2, Posted: 10, OnHold: 4}}
	rec := serve(newTestRouter(readModel), "/kura/v1/accounts/"+ids.NewV7().String()+"/balances/BRL?at=2026-12-13T18:55:54.079Z")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"available":"6"`) {
		t.Fatalf("status %d body %s", rec.Code, rec.Body)
	}
	if readModel.lastAt == nil || readModel.lastAt.Year() != 2026 {
		t.Errorf("at = %v", readModel.lastAt)
	}
}

func TestABalanceAtAnInstantInTheFutureIsRefused(t *testing.T) {
	router := newTestRouter(&stubReadModel{balance: domain.Balance{Version: 1}})
	balances := "/kura/v1/accounts/" + ids.NewV7().String() + "/balances"
	for _, path := range []string{balances, balances + "/BRL"} {
		past := serve(router, path+"?at="+testNow.Format(time.RFC3339Nano))
		if past.Code != http.StatusOK {
			t.Errorf("%s now: status %d body %s", path, past.Code, past.Body)
		}
		future := serve(router, path+"?at="+testNow.Add(time.Millisecond).Format(time.RFC3339Nano))
		if future.Code != http.StatusBadRequest || !strings.Contains(future.Body.String(), `"field":"query.at"`) ||
			!strings.Contains(future.Body.String(), string(errs.InvalidField.Code)) {
			t.Errorf("%s in the future: status %d body %s", path, future.Code, future.Body)
		}
	}
}

func TestQueryParametersAreValidated(t *testing.T) {
	router := newTestRouter(&stubReadModel{})
	account := ids.NewV7().String()
	for _, path := range []string{
		"/kura/v1/accounts/" + account + "/balances/brl",
		"/kura/v1/accounts/" + account + "/balances/BRL?balance_key=A%20B",
		"/kura/v1/accounts/" + account + "/balances/BRL?at=yesterday",
		"/kura/v1/accounts/" + account + "/balances?at=yesterday",
		"/kura/v1/accounts/" + account + "/statement",
		"/kura/v1/accounts/" + account + "/statement?asset=BRL&from=x",
		"/kura/v1/accounts/" + account + "/statement?asset=BRL&min_version=0",
		"/kura/v1/accounts/" + account + "/statement?asset=BRL&cursor=bad",
		"/kura/v1/accounts/not-a-uuid/balances",
		"/kura/v1/transactions/not-a-uuid",
		"/kura/v1/transactions?ledger_id=x",
		"/kura/v1/transactions?external_id=" + strings.Repeat("x", 256),
		"/kura/v1/holds?account_id=x",
		"/kura/v1/holds?status=expired",
		"/kura/v1/holds?cursor=bad",
		"/kura/v1/holds/not-a-uuid",
		"/kura/v1/holds/" + account + "?min_version=0",
	} {
		if rec := serve(router, path); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400: %s", path, rec.Code, rec.Body)
		}
	}
}

func TestGetTransactionWritesTheProjectedBody(t *testing.T) {
	rec := serve(newTestRouter(&stubReadModel{}), "/kura/v1/transactions/"+ids.NewV7().String())
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"id":"x"}` || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("status %d body %q content type %q", rec.Code, rec.Body, rec.Header().Get("Content-Type"))
	}
}

func TestEmptyQueryFilterIsRejectedWithItsField(t *testing.T) {
	router := newTestRouter(&stubReadModel{})
	account := ids.NewV7().String()
	for path, field := range map[string]string{
		"/kura/v1/accounts/" + account + "/statement?asset=":                   "asset",
		"/kura/v1/accounts/" + account + "/statement?asset=BRL&balance_key=":   "balance_key",
		"/kura/v1/accounts/" + account + "/balances?at=":                       "at",
		"/kura/v1/accounts/" + account + "/balances/BRL?min_version=":          "min_version",
		"/kura/v1/accounts/" + account + "/statement?asset=BRL&cursor=&from=x": "cursor",
		"/kura/v1/accounts?holder_id=":                                         "holder_id",
		"/kura/v1/accounts?ledger_id=" + ids.NewV7().String() + "&alias=":      "alias",
		"/kura/v1/holders?status=":                                             "status",
		"/kura/v1/ledgers?cursor=":                                             "cursor",
	} {
		rec := serve(router, path)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"field":"query.`+field+`"`) ||
			!strings.Contains(rec.Body.String(), string(errs.InvalidField.Code)) {
			t.Errorf("%s: status %d body %s", path, rec.Code, rec.Body)
		}
	}
}

func TestListTransactionsWritesTheProjectedBodies(t *testing.T) {
	readModel := &stubReadModel{}
	ledger := ids.NewV7()
	rec := serve(newTestRouter(readModel), "/kura/v1/transactions?ledger_id="+ledger.String()+"&external_id=e-1")
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), `{"data":[{"id":"t"}],"page":{"has_more":false`) {
		t.Fatalf("status %d body %s", rec.Code, rec.Body)
	}
	if f := readModel.txFilter; f.LedgerID == nil || *f.LedgerID != ledger || *f.ExternalID != "e-1" {
		t.Errorf("filter = %+v", f)
	}
}

func TestListHoldsWritesTheProjectedBodies(t *testing.T) {
	readModel := &stubReadModel{}
	account := ids.NewV7()
	rec := serve(newTestRouter(readModel), "/kura/v1/holds?account_id="+account.String()+"&status=pending&external_id=e-2")
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), `{"data":[{"id":"h"}]`) {
		t.Fatalf("status %d body %s", rec.Code, rec.Body)
	}
	if f := readModel.holdFilter; f.AccountID == nil || *f.AccountID != account || *f.Status != "pending" || *f.ExternalID != "e-2" {
		t.Errorf("filter = %+v", f)
	}
}

func TestGetHoldComparesMinVersion(t *testing.T) {
	router := newTestRouter(&stubReadModel{})
	rec := serve(router, "/kura/v1/holds/"+ids.NewV7().String()+"?min_version=1")
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"id":"h"}` {
		t.Fatalf("status %d body %s", rec.Code, rec.Body)
	}
	if rec := serve(router, "/kura/v1/holds/"+ids.NewV7().String()+"?min_version=2"); rec.Code != http.StatusConflict || rec.Header().Get("Retry-After") == "" {
		t.Errorf("behind: status %d", rec.Code)
	}
}

func TestStoredBodiesAreDocumentedAsTheContractTypes(t *testing.T) {
	api := httpkit.NewAPI(http.NewServeMux(), NewQueryRoutes(QueryUseCases{}, CatalogUseCases{}, clock.System(), slog.New(slog.DiscardHandler)))
	for path, schema := range map[string]string{
		"/kura/v1/ledgers":                          "LedgerList",
		"/kura/v1/ledgers/{ledger_id}":              "Ledger",
		"/kura/v1/holders/{holder_id}/accounts":     "AccountList",
		"/kura/v1/transactions":                     "TransactionList",
		"/kura/v1/ledgers/{ledger_id}/closes/{day}": "DailyClose",
	} {
		got := api.OpenAPI().Paths[path].Get.Responses["200"].Content["application/json"].Schema.Ref
		if got != "#/components/schemas/"+schema {
			t.Errorf("%s: schema %q, want %s", path, got, schema)
		}
	}
}
