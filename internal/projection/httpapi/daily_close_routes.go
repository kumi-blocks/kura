package httpapi

import (
	"encoding/json"
	"net/http"
	"net/url"
	"time"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-labs/kumi-core/go/page"

	"github.com/kumi-labs/core-kura/internal/platform/contractkit"
	"github.com/kumi-labs/core-kura/internal/platform/httpkit"
	"github.com/kumi-labs/core-kura/internal/projection/domain"
	"github.com/kumi-labs/core-kura/internal/projection/query"
)

const dayLayout = "2006-01-02"

func (q *QueryRoutes) ListDailyCloses(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.ListDailyClosesParams) {
	q.serve(w, r, "list_daily_closes", q.listDailyCloses)
}

func (q *QueryRoutes) GetDailyClose(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.DayPath) {
	q.serve(w, r, "get_daily_close", q.getDailyClose)
}

func (q *QueryRoutes) ListDailyCloseBalances(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.DayPath, _ ledgerrest.ListDailyCloseBalancesParams) {
	q.serve(w, r, "list_daily_close_balances", q.listDailyCloseBalances)
}

func (q *QueryRoutes) listDailyCloses(w http.ResponseWriter, r *http.Request) error {
	ledgerID, err := httpkit.ReadPathID(r, "ledger_id")
	if err != nil {
		return err
	}
	values := r.URL.Query()
	var problems httpkit.FieldErrors
	filter := domain.DailyCloseFilter{
		LedgerID: ledgerID,
		From:     readOptionalDay(values, "from", &problems),
		To:       readOptionalDay(values, "to", &problems),
	}
	if err = problems.ToError(); err != nil {
		return err
	}
	req, err := page.ParseQuery(values, page.Filters{"ledger_id": ledgerID.String(), "from": values.Get("from"), "to": values.Get("to")})
	if err != nil {
		return err
	}
	result, err := q.useCases.ListDailyCloses.Execute(r.Context(), query.ListDailyClosesInput{Filter: filter, Request: req})
	if err != nil {
		return err
	}
	data := make([]json.RawMessage, 0, len(result.Items))
	for _, item := range result.Items {
		data = append(data, item.Body)
	}
	return q.respond(r.Context(), w, rawList{Data: data, Page: contractkit.ToPage(result.Info())})
}

func (q *QueryRoutes) getDailyClose(w http.ResponseWriter, r *http.Request) error {
	in, err := readDailyClosePath(r)
	if err != nil {
		return err
	}
	result, err := q.useCases.GetDailyClose.Execute(r.Context(), in)
	if err != nil {
		return err
	}
	return q.respond(r.Context(), w, result.Body)
}

func (q *QueryRoutes) listDailyCloseBalances(w http.ResponseWriter, r *http.Request) error {
	in, err := readDailyClosePath(r)
	if err != nil {
		return err
	}
	values := r.URL.Query()
	var problems httpkit.FieldErrors
	filter := domain.DailyCloseBalanceFilter{LedgerID: in.LedgerID, Day: in.Day, AccountID: readOptionalID(values, "account_id", &problems)}
	if values.Has("asset") {
		asset := values.Get("asset")
		problems.CheckPattern("asset", asset, httpkit.AssetCodePattern)
		filter.Asset = &asset
	}
	if err = problems.ToError(); err != nil {
		return err
	}
	req, err := page.ParseQuery(values, page.Filters{
		"ledger_id": in.LedgerID.String(), "day": in.Day.Format(dayLayout),
		"account_id": values.Get("account_id"), "asset": values.Get("asset"),
	})
	if err != nil {
		return err
	}
	result, err := q.useCases.ListDailyCloseBalances.Execute(r.Context(), query.ListDailyCloseBalancesInput{Filter: filter, Request: req})
	if err != nil {
		return err
	}
	data := make([]json.RawMessage, 0, len(result.Items))
	for _, item := range result.Items {
		data = append(data, item.Body)
	}
	return q.respond(r.Context(), w, rawList{Data: data, Page: contractkit.ToPage(result.Info())})
}

func readDailyClosePath(r *http.Request) (query.GetDailyCloseInput, error) {
	ledgerID, err := httpkit.ReadPathID(r, "ledger_id")
	if err != nil {
		return query.GetDailyCloseInput{}, err
	}
	day, err := time.Parse(dayLayout, r.PathValue("day"))
	if err != nil {
		var problems httpkit.FieldErrors
		problems.Add("day", "must be a date, YYYY-MM-DD")
		return query.GetDailyCloseInput{}, problems.ToError()
	}
	return query.GetDailyCloseInput{LedgerID: ledgerID, Day: day}, nil
}

func readOptionalDay(values url.Values, name string, problems *httpkit.FieldErrors) *time.Time {
	if !values.Has(name) {
		return nil
	}
	day, err := time.Parse(dayLayout, values.Get(name))
	if err != nil {
		problems.Add(name, "must be a date, YYYY-MM-DD")
		return nil
	}
	return &day
}
