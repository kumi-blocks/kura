package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kumi-labs/kumi-core/go/errs"
	"github.com/kumi-labs/kumi-core/go/ids"
	"github.com/kumi-labs/kumi-core/go/page"

	"github.com/kumi-labs/core-kura/internal/platform/httpkit"
	"github.com/kumi-labs/core-kura/internal/projection/domain"
	"github.com/kumi-labs/core-kura/internal/projection/query"
)

type stubReadModel struct {
	balance domain.Balance
	lastAt  *time.Time
}

func (s *stubReadModel) GetTransaction(context.Context, ids.UUID) (domain.Transaction, error) {
	return domain.Transaction{Version: 1, Body: []byte(`{"id":"x"}`)}, nil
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
	logger := slog.New(slog.DiscardHandler)
	routes := NewQueryRoutes(QueryUseCases{
		GetTransaction: query.NewGetTransaction(readModel),
		GetBalance:     query.NewGetBalance(readModel),
		ListBalances:   query.NewListBalances(readModel),
		GetStatement:   query.NewGetStatement(readModel),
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
	rec := serve(router, "/v1/accounts/"+ids.NewV7().String()+"/balances/BRL?min_version=3")
	if rec.Code != http.StatusConflict || rec.Header().Get("Retry-After") != "1" || !strings.Contains(rec.Body.String(), string(errs.Conflict.Code)) {
		t.Fatalf("status %d, Retry-After %q, body %s", rec.Code, rec.Header().Get("Retry-After"), rec.Body)
	}
}

func TestGetBalanceReadsAt(t *testing.T) {
	readModel := &stubReadModel{balance: domain.Balance{Version: 2, Posted: 10, OnHold: 4}}
	rec := serve(newTestRouter(readModel), "/v1/accounts/"+ids.NewV7().String()+"/balances/BRL?at=2026-12-13T18:55:54.079Z")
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
		"/v1/accounts/" + account + "/balances/brl",
		"/v1/accounts/" + account + "/balances/BRL?balance_key=A%20B",
		"/v1/accounts/" + account + "/balances/BRL?at=yesterday",
		"/v1/accounts/" + account + "/balances?at=yesterday",
		"/v1/accounts/" + account + "/statement",
		"/v1/accounts/" + account + "/statement?asset=BRL&from=x",
		"/v1/accounts/" + account + "/statement?asset=BRL&min_version=0",
		"/v1/accounts/" + account + "/statement?asset=BRL&cursor=bad",
		"/v1/accounts/not-a-uuid/balances",
		"/v1/transactions/not-a-uuid",
	} {
		if rec := serve(router, path); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400: %s", path, rec.Code, rec.Body)
		}
	}
}

func TestGetTransactionWritesTheProjectedBody(t *testing.T) {
	rec := serve(newTestRouter(&stubReadModel{}), "/v1/transactions/"+ids.NewV7().String())
	if rec.Code != http.StatusOK || rec.Body.String() != `{"id":"x"}` || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("status %d body %s", rec.Code, rec.Body)
	}
}

func TestEmptyQueryFilterIsRejectedWithItsField(t *testing.T) {
	router := newTestRouter(&stubReadModel{})
	account := ids.NewV7().String()
	for path, field := range map[string]string{
		"/v1/accounts/" + account + "/statement?asset=":                   "asset",
		"/v1/accounts/" + account + "/statement?asset=BRL&balance_key=":   "balance_key",
		"/v1/accounts/" + account + "/balances?at=":                       "at",
		"/v1/accounts/" + account + "/balances/BRL?min_version=":          "min_version",
		"/v1/accounts/" + account + "/statement?asset=BRL&cursor=&from=x": "cursor",
	} {
		rec := serve(router, path)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"field":"`+field+`"`) ||
			!strings.Contains(rec.Body.String(), string(errs.InvalidField.Code)) {
			t.Errorf("%s: status %d body %s", path, rec.Code, rec.Body)
		}
	}
}
