package httpapi

import (
	"context"
	"log/slog"
	"net/http"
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

type stubDailyCloses struct {
	closed        bool
	filter        domain.DailyCloseFilter
	balanceFilter domain.DailyCloseBalanceFilter
}

func (s *stubDailyCloses) GetDailyClose(_ context.Context, ledgerID ids.UUID, day time.Time) (domain.DailyClose, error) {
	if !s.closed {
		return domain.DailyClose{}, errs.New(errs.NotFound, "daily close not found")
	}
	return domain.DailyClose{LedgerID: ledgerID, Day: day, Body: []byte(`{"day":"` + day.Format(dayLayout) + `"}`)}, nil
}

func (s *stubDailyCloses) ListDailyCloses(_ context.Context, filter domain.DailyCloseFilter, _ page.Request) ([]domain.DailyClose, error) {
	s.filter = filter
	return []domain.DailyClose{{Day: time.Date(2027, 1, 15, 0, 0, 0, 0, time.UTC), Body: []byte(`{"day":"2027-01-15"}`)}}, nil
}

func (s *stubDailyCloses) ListDailyCloseBalances(_ context.Context, filter domain.DailyCloseBalanceFilter, _ page.Request) ([]domain.DailyCloseBalance, error) {
	s.balanceFilter = filter
	return []domain.DailyCloseBalance{{Body: []byte(`{"asset":"BRL"}`)}}, nil
}

func newDailyCloseRouter(readModel domain.DailyCloseReadModel) http.Handler {
	logger := slog.New(slog.DiscardHandler)
	routes := NewQueryRoutes(QueryUseCases{
		GetDailyClose:          query.NewGetDailyClose(readModel),
		ListDailyCloses:        query.NewListDailyCloses(readModel),
		ListDailyCloseBalances: query.NewListDailyCloseBalances(readModel),
	}, CatalogUseCases{}, logger)
	return httpkit.NewRouter(logger, func(next http.Handler) http.Handler { return next }, struct {
		*QueryRoutes
		httpkit.NotServed
	}{QueryRoutes: routes})
}

func TestListDailyClosesFiltersByDay(t *testing.T) {
	readModel := &stubDailyCloses{}
	ledger := ids.NewV7()
	rec := serve(newDailyCloseRouter(readModel), "/ledger/v1/ledgers/"+ledger.String()+"/closes?from=2027-01-01&to=2027-01-31")
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), `{"data":[{"day":"2027-01-15"}],"page":{"has_more":false`) {
		t.Fatalf("status %d body %s", rec.Code, rec.Body)
	}
	if f := readModel.filter; f.LedgerID != ledger || f.From.Format(dayLayout) != "2027-01-01" || f.To.Format(dayLayout) != "2027-01-31" {
		t.Errorf("filter %+v", f)
	}
}

func TestGetDailyCloseAnswersTheProjectedBodyOrNotFound(t *testing.T) {
	path := "/ledger/v1/ledgers/" + ids.NewV7().String() + "/closes/2027-01-15"
	if rec := serve(newDailyCloseRouter(&stubDailyCloses{}), path); rec.Code != http.StatusNotFound {
		t.Fatalf("not closed: status %d body %s", rec.Code, rec.Body)
	}
	rec := serve(newDailyCloseRouter(&stubDailyCloses{closed: true}), path)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"day":"2027-01-15"}` {
		t.Fatalf("status %d body %s", rec.Code, rec.Body)
	}
}

func TestListDailyCloseBalancesFiltersByAccountAndAsset(t *testing.T) {
	readModel := &stubDailyCloses{closed: true}
	account := ids.NewV7()
	rec := serve(newDailyCloseRouter(readModel), "/ledger/v1/ledgers/"+ids.NewV7().String()+"/closes/2027-01-15/balances?account_id="+account.String()+"&asset=BRL")
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), `{"data":[{"asset":"BRL"}]`) {
		t.Fatalf("status %d body %s", rec.Code, rec.Body)
	}
	if f := readModel.balanceFilter; f.AccountID == nil || *f.AccountID != account || *f.Asset != "BRL" || f.Day.Format(dayLayout) != "2027-01-15" {
		t.Errorf("filter %+v", f)
	}
	if rec := serve(newDailyCloseRouter(&stubDailyCloses{}), "/ledger/v1/ledgers/"+ids.NewV7().String()+"/closes/2027-01-15/balances"); rec.Code != http.StatusNotFound {
		t.Fatalf("not closed: status %d", rec.Code)
	}
}

func TestDailyCloseParametersAreValidated(t *testing.T) {
	router := newDailyCloseRouter(&stubDailyCloses{closed: true})
	ledger := "/ledger/v1/ledgers/" + ids.NewV7().String()
	for _, path := range []string{
		ledger + "/closes?from=yesterday",
		ledger + "/closes?to=2027-02-30",
		ledger + "/closes?cursor=bad",
		ledger + "/closes/15-01-2027",
		ledger + "/closes/2027-01-15/balances?asset=brl",
		ledger + "/closes/2027-01-15/balances?account_id=x",
		"/ledger/v1/ledgers/not-a-uuid/closes",
	} {
		if rec := serve(router, path); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400: %s", path, rec.Code, rec.Body)
		}
	}
}
