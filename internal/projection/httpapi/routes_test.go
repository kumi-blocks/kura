package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/page"

	"github.com/kumi-blocks/kura/internal/platform/httpkit"
	"github.com/kumi-blocks/kura/internal/projection/domain"
	"github.com/kumi-blocks/kura/internal/projection/query"
)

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
	}, logger)
	return httpkit.NewRouter(logger, func(next http.Handler) http.Handler { return next }, struct {
		*QueryRoutes
		httpkit.NotServed
	}{QueryRoutes: routes})
}

func serve(router http.Handler, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func TestBehindProjectionAnswersConflictWithRetryAfter(t *testing.T) {
	router := newTestRouter(&stubReadModel{balance: domain.Balance{Version: 2}})
	rec := serve(router, "/ledger/v1/accounts/"+ids.NewV7().String()+"/balances/BRL?min_version=3")
	if rec.Code != http.StatusConflict || rec.Header().Get("Retry-After") != "1" || !strings.Contains(rec.Body.String(), string(errs.Conflict.Code)) {
		t.Fatalf("status %d, Retry-After %q, body %s", rec.Code, rec.Header().Get("Retry-After"), rec.Body)
	}
}

func TestGetBalanceReadsAt(t *testing.T) {
	readModel := &stubReadModel{balance: domain.Balance{Version: 2, Posted: 10, OnHold: 4}}
	rec := serve(newTestRouter(readModel), "/ledger/v1/accounts/"+ids.NewV7().String()+"/balances/BRL?at=2026-12-13T18:55:54.079Z")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"available":"6"`) {
		t.Fatalf("status %d body %s", rec.Code, rec.Body)
	}
	if readModel.lastAt == nil || readModel.lastAt.Year() != 2026 {
		t.Errorf("at = %v", readModel.lastAt)
	}
}

func TestQueryParametersAreValidated(t *testing.T) {
	router := newTestRouter(&stubReadModel{})
	account := ids.NewV7().String()
	for _, path := range []string{
		"/ledger/v1/accounts/" + account + "/balances/brl",
		"/ledger/v1/accounts/" + account + "/balances/BRL?balance_key=A%20B",
		"/ledger/v1/accounts/" + account + "/balances/BRL?at=yesterday",
		"/ledger/v1/accounts/" + account + "/balances?at=yesterday",
		"/ledger/v1/accounts/" + account + "/statement",
		"/ledger/v1/accounts/" + account + "/statement?asset=BRL&from=x",
		"/ledger/v1/accounts/" + account + "/statement?asset=BRL&min_version=0",
		"/ledger/v1/accounts/" + account + "/statement?asset=BRL&cursor=bad",
		"/ledger/v1/accounts/not-a-uuid/balances",
		"/ledger/v1/transactions/not-a-uuid",
		"/ledger/v1/transactions?ledger_id=x",
		"/ledger/v1/transactions?external_id=" + strings.Repeat("x", 256),
		"/ledger/v1/holds?account_id=x",
		"/ledger/v1/holds?status=expired",
		"/ledger/v1/holds?cursor=bad",
		"/ledger/v1/holds/not-a-uuid",
		"/ledger/v1/holds/" + account + "?min_version=0",
	} {
		if rec := serve(router, path); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400: %s", path, rec.Code, rec.Body)
		}
	}
}

func TestGetTransactionWritesTheProjectedBody(t *testing.T) {
	rec := serve(newTestRouter(&stubReadModel{}), "/ledger/v1/transactions/"+ids.NewV7().String())
	if rec.Code != http.StatusOK || rec.Body.String() != `{"id":"x"}` || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("status %d body %s", rec.Code, rec.Body)
	}
}

func TestEmptyQueryFilterIsRejectedWithItsField(t *testing.T) {
	router := newTestRouter(&stubReadModel{})
	account := ids.NewV7().String()
	for path, field := range map[string]string{
		"/ledger/v1/accounts/" + account + "/statement?asset=":                   "asset",
		"/ledger/v1/accounts/" + account + "/statement?asset=BRL&balance_key=":   "balance_key",
		"/ledger/v1/accounts/" + account + "/balances?at=":                       "at",
		"/ledger/v1/accounts/" + account + "/balances/BRL?min_version=":          "min_version",
		"/ledger/v1/accounts/" + account + "/statement?asset=BRL&cursor=&from=x": "cursor",
	} {
		rec := serve(router, path)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"field":"`+field+`"`) ||
			!strings.Contains(rec.Body.String(), string(errs.InvalidField.Code)) {
			t.Errorf("%s: status %d body %s", path, rec.Code, rec.Body)
		}
	}
}

func TestListTransactionsWritesTheProjectedBodies(t *testing.T) {
	readModel := &stubReadModel{}
	ledger := ids.NewV7()
	rec := serve(newTestRouter(readModel), "/ledger/v1/transactions?ledger_id="+ledger.String()+"&external_id=e-1")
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
	rec := serve(newTestRouter(readModel), "/ledger/v1/holds?account_id="+account.String()+"&status=pending&external_id=e-2")
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), `{"data":[{"id":"h"}]`) {
		t.Fatalf("status %d body %s", rec.Code, rec.Body)
	}
	if f := readModel.holdFilter; f.AccountID == nil || *f.AccountID != account || *f.Status != "pending" || *f.ExternalID != "e-2" {
		t.Errorf("filter = %+v", f)
	}
}

func TestGetHoldComparesMinVersion(t *testing.T) {
	router := newTestRouter(&stubReadModel{})
	rec := serve(router, "/ledger/v1/holds/"+ids.NewV7().String()+"?min_version=1")
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"id":"h"}` {
		t.Fatalf("status %d body %s", rec.Code, rec.Body)
	}
	if rec := serve(router, "/ledger/v1/holds/"+ids.NewV7().String()+"?min_version=2"); rec.Code != http.StatusConflict || rec.Header().Get("Retry-After") == "" {
		t.Errorf("behind: status %d", rec.Code)
	}
}
