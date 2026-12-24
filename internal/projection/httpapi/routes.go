package httpapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"reflect"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/page"

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/kura/internal/platform/contractkit"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
	"github.com/kumi-blocks/kura/internal/projection/contract"
	"github.com/kumi-blocks/kura/internal/projection/domain"
	"github.com/kumi-blocks/kura/internal/projection/query"
)

type QueryUseCases struct {
	GetTransaction            *query.GetTransaction
	ListTransactions          *query.ListTransactions
	GetHold                   *query.GetHold
	ListHolds                 *query.ListHolds
	GetBalance                *query.GetBalance
	ListBalances              *query.ListBalances
	GetStatement              *query.GetStatement
	GetScheduledTransaction   *query.GetScheduledTransaction
	ListScheduledTransactions *query.ListScheduledTransactions
	GetDailyClose             *query.GetDailyClose
	ListDailyCloses           *query.ListDailyCloses
	ListDailyCloseBalances    *query.ListDailyCloseBalances
}

// QueryRoutes are the operations of the query surface answered from the read model.
type QueryRoutes struct {
	useCases QueryUseCases
	catalog  CatalogUseCases
	clock    clock.Clock
	logger   *slog.Logger
}

func NewQueryRoutes(useCases QueryUseCases, catalog CatalogUseCases, c clock.Clock, logger *slog.Logger) *QueryRoutes {
	return &QueryRoutes{useCases: useCases, catalog: catalog, clock: c, logger: logger}
}

func (q *QueryRoutes) getTransaction(ctx context.Context, in *getTransactionInput) (*transactionOutput, error) {
	transaction, err := q.useCases.GetTransaction.Execute(ctx, query.GetTransactionInput{
		ID: in.TransactionID, MinVersion: readOptionalVersion(in.MinVersion),
	})
	if err != nil {
		return nil, httpkit.ToRetryable(err)
	}
	return &transactionOutput{Body: apitypes.Stored[apitypes.Transaction](transaction.Body)}, nil
}

func (q *QueryRoutes) listTransactions(ctx context.Context, in *listTransactionsInput) (*transactionListOutput, error) {
	req, err := in.ParsePage(page.Filters{"ledger_id": formatOptionalID(in.LedgerID), "external_id": in.ExternalID})
	if err != nil {
		return nil, err
	}
	filter := domain.TransactionFilter{LedgerID: readOptionalID(in.LedgerID), ExternalID: readOptionalString(in.ExternalID)}
	result, err := q.useCases.ListTransactions.Execute(ctx, query.ListTransactionsInput{Filter: filter, Request: req})
	if err != nil {
		return nil, httpkit.ToRetryable(err)
	}
	return &transactionListOutput{Body: toStoredList[apitypes.TransactionList](result, readTransactionBody)}, nil
}

func (q *QueryRoutes) getHold(ctx context.Context, in *getHoldInput) (*holdOutput, error) {
	hold, err := q.useCases.GetHold.Execute(ctx, query.GetHoldInput{ID: in.HoldID, MinVersion: readOptionalVersion(in.MinVersion)})
	if err != nil {
		return nil, httpkit.ToRetryable(err)
	}
	return &holdOutput{Body: apitypes.Stored[apitypes.Hold](hold.Body)}, nil
}

func (q *QueryRoutes) listHolds(ctx context.Context, in *listHoldsInput) (*holdListOutput, error) {
	req, err := in.ParsePage(page.Filters{
		"account_id": formatOptionalID(in.AccountID), "status": string(in.Status), "external_id": in.ExternalID,
	})
	if err != nil {
		return nil, err
	}
	filter := domain.HoldFilter{
		AccountID:  readOptionalID(in.AccountID),
		Status:     readOptionalString(string(in.Status)),
		ExternalID: readOptionalString(in.ExternalID),
	}
	result, err := q.useCases.ListHolds.Execute(ctx, query.ListHoldsInput{Filter: filter, Request: req})
	if err != nil {
		return nil, httpkit.ToRetryable(err)
	}
	return &holdListOutput{Body: toStoredList[apitypes.HoldList](result, readHoldBody)}, nil
}

func (q *QueryRoutes) getBalance(ctx context.Context, in *getBalanceInput) (*balanceOutput, error) {
	if err := q.refuseFuture(in.At); err != nil {
		return nil, err
	}
	balance, err := q.useCases.GetBalance.Execute(ctx, query.GetBalanceInput{
		Ref:        domain.BalanceRef{AccountID: in.AccountID, Asset: in.Asset, BalanceKey: in.BalanceKey},
		At:         readOptionalTime(in.At),
		MinVersion: readOptionalVersion(in.MinVersion),
	})
	if err != nil {
		return nil, httpkit.ToRetryable(err)
	}
	return &balanceOutput{Body: contract.ToBalance(balance)}, nil
}

func (q *QueryRoutes) listBalances(ctx context.Context, in *listBalancesInput) (*balanceListOutput, error) {
	if err := q.refuseFuture(in.At); err != nil {
		return nil, err
	}
	req, err := in.ParsePage(page.Filters{"account_id": in.AccountID.String(), "at": formatOptionalTime(in.At)})
	if err != nil {
		return nil, err
	}
	result, err := q.useCases.ListBalances.Execute(ctx, query.ListBalancesInput{
		AccountID: in.AccountID, At: readOptionalTime(in.At), Request: req,
	})
	if err != nil {
		return nil, httpkit.ToRetryable(err)
	}
	list := apitypes.BalanceList{Data: make([]apitypes.Balance, 0, len(result.Items)), Page: contractkit.ToPage(result.Info())}
	for _, balance := range result.Items {
		list.Data = append(list.Data, contract.ToBalance(balance))
	}
	return &balanceListOutput{Body: list}, nil
}

func (q *QueryRoutes) getStatement(ctx context.Context, in *getStatementInput) (*statementListOutput, error) {
	ref := domain.BalanceRef{AccountID: in.AccountID, Asset: in.Asset, BalanceKey: in.BalanceKey}
	req, err := in.ParsePage(page.Filters{
		"account_id": ref.AccountID.String(), "asset": ref.Asset, "balance_key": ref.BalanceKey,
		"from": formatOptionalTime(in.From), "to": formatOptionalTime(in.To),
	})
	if err != nil {
		return nil, err
	}
	result, err := q.useCases.GetStatement.Execute(ctx, query.GetStatementInput{
		Filter:     domain.StatementFilter{BalanceRef: ref, From: readOptionalTime(in.From), To: readOptionalTime(in.To)},
		MinVersion: readOptionalVersion(in.MinVersion),
		Request:    req,
	})
	if err != nil {
		return nil, httpkit.ToRetryable(err)
	}
	list := apitypes.StatementList{Data: make([]apitypes.StatementEntry, 0, len(result.Items)), Page: contractkit.ToPage(result.Info())}
	for _, entry := range result.Items {
		list.Data = append(list.Data, contract.ToStatementEntry(entry))
	}
	return &statementListOutput{Body: list}, nil
}

// storedList is a list of bodies the read model keeps already encoded, answered as they were stored and documented
// as L, the list type of the contract.
type storedList[L any] struct {
	Data []json.RawMessage `json:"data"`
	Page apitypes.Page     `json:"page"`
}

func (storedList[L]) Schema(r huma.Registry) *huma.Schema {
	return r.Schema(reflect.TypeFor[L](), true, "")
}

func toStoredList[L, T any](result page.Page[T], readBody func(T) json.RawMessage) storedList[L] {
	data := make([]json.RawMessage, 0, len(result.Items))
	for _, item := range result.Items {
		data = append(data, readBody(item))
	}
	return storedList[L]{Data: data, Page: contractkit.ToPage(result.Info())}
}

func readTransactionBody(transaction domain.Transaction) json.RawMessage {
	return transaction.Body
}

func readHoldBody(hold domain.Hold) json.RawMessage {
	return hold.Body
}

func readSnapshotBody(snapshot domain.Snapshot) json.RawMessage {
	return snapshot.Body
}

func readOptionalVersion(version int64) *int64 {
	if version == 0 {
		return nil
	}
	return &version
}

func readOptionalID(id ids.UUID) *ids.UUID {
	if id.IsNil() {
		return nil
	}
	return &id
}

func readOptionalString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

// refuseFuture keeps the balance at an instant from changing after it was read: a later transaction could still fall
// before an instant in the future.
func (q *QueryRoutes) refuseFuture(at time.Time) error {
	var problems httpkit.FieldErrors
	if at.After(q.clock.Now()) {
		problems.Add("query.at", "must not be in the future")
	}
	return problems.ToError()
}

func readOptionalTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func formatOptionalID(id ids.UUID) string {
	if id.IsNil() {
		return ""
	}
	return id.String()
}

func formatOptionalTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339Nano)
}
