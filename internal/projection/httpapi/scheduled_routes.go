package httpapi

import (
	"net/http"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-labs/kumi-core/go/page"

	"github.com/kumi-labs/core-kura/internal/platform/httpkit"
	"github.com/kumi-labs/core-kura/internal/projection/domain"
	"github.com/kumi-labs/core-kura/internal/projection/query"
)

func (q *QueryRoutes) GetScheduledTransaction(w http.ResponseWriter, r *http.Request, _ ledgerrest.ScheduledTransactionId, _ ledgerrest.GetScheduledTransactionParams) {
	q.serve(w, r, "get_scheduled_transaction", q.getScheduledTransaction)
}

func (q *QueryRoutes) ListScheduledTransactions(w http.ResponseWriter, r *http.Request, _ ledgerrest.ListScheduledTransactionsParams) {
	q.serve(w, r, "list_scheduled_transactions", q.listScheduledTransactions)
}

func (q *QueryRoutes) getScheduledTransaction(w http.ResponseWriter, r *http.Request) error {
	id, minVersion, err := readPathIDAndMinVersion(r, "scheduled_transaction_id")
	if err != nil {
		return err
	}
	return q.respondSnapshot(w, r)(q.useCases.GetScheduledTransaction.Execute(r.Context(),
		query.GetScheduledTransactionInput{ID: id, MinVersion: minVersion}))
}

func (q *QueryRoutes) listScheduledTransactions(w http.ResponseWriter, r *http.Request) error {
	values := r.URL.Query()
	var (
		filter   domain.ScheduledTransactionFilter
		problems httpkit.FieldErrors
	)
	filter.LedgerID = readOptionalID(values, "ledger_id", &problems)
	filter.ExternalID = readOptionalExternalID(values, &problems)
	if values.Has("status") {
		status := values.Get("status")
		if !ledgerrest.ScheduledTransactionStatus(status).Valid() {
			problems.Add("status", "must be scheduled, posted, failed or canceled")
		}
		filter.Status = &status
	}
	if err := problems.ToError(); err != nil {
		return err
	}
	req, err := page.ParseQuery(values, page.Filters{
		"ledger_id": values.Get("ledger_id"), "status": values.Get("status"), "external_id": values.Get("external_id"),
	})
	if err != nil {
		return err
	}
	return q.respondPage(w, r)(q.useCases.ListScheduledTransactions.Execute(r.Context(),
		query.ListScheduledTransactionsInput{Filter: filter, Request: req}))
}
