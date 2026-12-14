package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-labs/kumi-core/go/errs"
	"github.com/kumi-labs/kumi-core/go/page"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"

	"github.com/kumi-labs/core-kura/internal/platform/contractkit"
	"github.com/kumi-labs/core-kura/internal/platform/httpkit"
	"github.com/kumi-labs/core-kura/internal/projection/contract"
	"github.com/kumi-labs/core-kura/internal/projection/domain"
	"github.com/kumi-labs/core-kura/internal/projection/query"
)

const retryAfterSeconds = 1

var projectionTracer = otel.Tracer("github.com/kumi-labs/core-kura/internal/projection/httpapi")

type QueryUseCases struct {
	GetTransaction *query.GetTransaction
	GetBalance     *query.GetBalance
	ListBalances   *query.ListBalances
	GetStatement   *query.GetStatement
}

// QueryRoutes are the operations of the query surface answered from the read model.
type QueryRoutes struct {
	useCases QueryUseCases
	logger   *slog.Logger
}

func NewQueryRoutes(useCases QueryUseCases, logger *slog.Logger) *QueryRoutes {
	return &QueryRoutes{useCases: useCases, logger: logger}
}

func (q *QueryRoutes) GetTransaction(w http.ResponseWriter, r *http.Request, _ ledgerrest.TransactionId, _ ledgerrest.GetTransactionParams) {
	q.serve(w, r, "get_transaction", q.getTransaction)
}

func (q *QueryRoutes) ListBalances(w http.ResponseWriter, r *http.Request, _ ledgerrest.AccountId, _ ledgerrest.ListBalancesParams) {
	q.serve(w, r, "list_balances", q.listBalances)
}

func (q *QueryRoutes) GetBalance(w http.ResponseWriter, r *http.Request, _ ledgerrest.AccountId, _ ledgerrest.AssetCodePath, _ ledgerrest.GetBalanceParams) {
	q.serve(w, r, "get_balance", q.getBalance)
}

func (q *QueryRoutes) GetStatement(w http.ResponseWriter, r *http.Request, _ ledgerrest.AccountId, _ ledgerrest.GetStatementParams) {
	q.serve(w, r, "get_statement", q.getStatement)
}

func (q *QueryRoutes) serve(w http.ResponseWriter, r *http.Request, useCase string, fn func(w http.ResponseWriter, r *http.Request) error) {
	ctx, span := projectionTracer.Start(r.Context(), "handler."+useCase, trace.WithSpanKind(trace.SpanKindServer))
	defer span.End()
	r = r.WithContext(ctx)
	err := httpkit.CheckQueryValues(r.URL.Query())
	if err == nil {
		err = fn(w, r)
	}
	if err != nil {
		if errs.HasCode(err, errs.Conflict) {
			w.Header().Set("Retry-After", strconv.Itoa(retryAfterSeconds))
		}
		httpkit.WriteError(w, r, q.logger, err)
	}
}

func (q *QueryRoutes) getTransaction(w http.ResponseWriter, r *http.Request) error {
	id, err := httpkit.ReadPathID(r, "transaction_id")
	if err != nil {
		return err
	}
	minVersion, err := httpkit.ReadMinVersion(r)
	if err != nil {
		return err
	}
	transaction, err := q.useCases.GetTransaction.Execute(r.Context(), query.GetTransactionInput{ID: id, MinVersion: minVersion})
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(transaction.Body); err != nil {
		q.logger.WarnContext(r.Context(), "write response failed", "error", err)
	}
	return nil
}

func (q *QueryRoutes) getBalance(w http.ResponseWriter, r *http.Request) error {
	ref, err := readBalanceRef(r, r.PathValue("asset"))
	if err != nil {
		return err
	}
	minVersion, err := httpkit.ReadMinVersion(r)
	if err != nil {
		return err
	}
	at, err := readOptionalTime(r, "at")
	if err != nil {
		return err
	}
	balance, err := q.useCases.GetBalance.Execute(r.Context(), query.GetBalanceInput{Ref: ref, At: at, MinVersion: minVersion})
	if err != nil {
		return err
	}
	return q.respond(r.Context(), w, contract.ToBalance(balance))
}

func (q *QueryRoutes) listBalances(w http.ResponseWriter, r *http.Request) error {
	accountID, err := httpkit.ReadPathID(r, "account_id")
	if err != nil {
		return err
	}
	at, err := readOptionalTime(r, "at")
	if err != nil {
		return err
	}
	values := r.URL.Query()
	req, err := page.ParseQuery(values, page.Filters{"account_id": accountID.String(), "at": values.Get("at")})
	if err != nil {
		return err
	}
	result, err := q.useCases.ListBalances.Execute(r.Context(), query.ListBalancesInput{AccountID: accountID, At: at, Request: req})
	if err != nil {
		return err
	}
	list := ledgerrest.BalanceList{Data: make([]ledgerrest.Balance, 0, len(result.Items)), Page: contractkit.ToPage(result.Info())}
	for _, balance := range result.Items {
		list.Data = append(list.Data, contract.ToBalance(balance))
	}
	return q.respond(r.Context(), w, list)
}

func (q *QueryRoutes) getStatement(w http.ResponseWriter, r *http.Request) error {
	values := r.URL.Query()
	ref, err := readBalanceRef(r, values.Get("asset"))
	if err != nil {
		return err
	}
	filter := domain.StatementFilter{BalanceRef: ref}
	if filter.From, err = readOptionalTime(r, "from"); err != nil {
		return err
	}
	if filter.To, err = readOptionalTime(r, "to"); err != nil {
		return err
	}
	minVersion, err := httpkit.ReadMinVersion(r)
	if err != nil {
		return err
	}
	req, err := page.ParseQuery(values, page.Filters{
		"account_id": ref.AccountID.String(), "asset": ref.Asset, "balance_key": ref.BalanceKey,
		"from": values.Get("from"), "to": values.Get("to"),
	})
	if err != nil {
		return err
	}
	result, err := q.useCases.GetStatement.Execute(r.Context(), query.GetStatementInput{Filter: filter, MinVersion: minVersion, Request: req})
	if err != nil {
		return err
	}
	list := ledgerrest.StatementList{Data: make([]ledgerrest.StatementEntry, 0, len(result.Items)), Page: contractkit.ToPage(result.Info())}
	for _, entry := range result.Items {
		list.Data = append(list.Data, contract.ToStatementEntry(entry))
	}
	return q.respond(r.Context(), w, list)
}

func (q *QueryRoutes) respond(ctx context.Context, w http.ResponseWriter, body any) error {
	if err := httpkit.WriteJSON(w, http.StatusOK, body); err != nil {
		q.logger.WarnContext(ctx, "write response failed", "error", err)
	}
	return nil
}

func readBalanceRef(r *http.Request, asset string) (domain.BalanceRef, error) {
	accountID, err := httpkit.ReadPathID(r, "account_id")
	if err != nil {
		return domain.BalanceRef{}, err
	}
	key := r.URL.Query().Get("balance_key")
	if key == "" {
		key = domain.DefaultBalanceKey
	}
	var problems httpkit.FieldErrors
	problems.CheckPattern("asset", asset, httpkit.AssetCodePattern)
	problems.CheckPattern("balance_key", key, httpkit.BalanceKeyPattern)
	return domain.BalanceRef{AccountID: accountID, Asset: asset, BalanceKey: key}, problems.ToError()
}

func readOptionalTime(r *http.Request, name string) (*time.Time, error) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return nil, nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		var problems httpkit.FieldErrors
		problems.Add(name, "must be an RFC 3339 date-time")
		return nil, problems.ToError()
	}
	return &parsed, nil
}
