package httpapi

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/page"

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
	"github.com/kumi-blocks/kura/internal/projection/domain"
	"github.com/kumi-blocks/kura/internal/projection/query"
)

func (q *QueryRoutes) getScheduledTransaction(ctx context.Context, in *getScheduledTransactionInput) (*scheduledTransactionOutput, error) {
	snapshot, err := q.useCases.GetScheduledTransaction.Execute(ctx, query.GetScheduledTransactionInput{
		ID: in.ScheduledTransactionID, MinVersion: readOptionalVersion(in.MinVersion),
	})
	if err != nil {
		return nil, httpkit.ToRetryable(err)
	}
	return &scheduledTransactionOutput{Body: apitypes.Stored[apitypes.ScheduledTransaction](snapshot.Body)}, nil
}

func (q *QueryRoutes) listScheduledTransactions(ctx context.Context, in *listScheduledTransactionsInput) (*scheduledTransactionListOutput, error) {
	req, err := in.ParsePage(page.Filters{
		"ledger_id": formatOptionalID(in.LedgerID), "status": string(in.Status), "external_id": in.ExternalID,
	})
	if err != nil {
		return nil, err
	}
	filter := domain.ScheduledTransactionFilter{
		LedgerID:   readOptionalID(in.LedgerID),
		Status:     readOptionalString(string(in.Status)),
		ExternalID: readOptionalString(in.ExternalID),
	}
	result, err := q.useCases.ListScheduledTransactions.Execute(ctx, query.ListScheduledTransactionsInput{Filter: filter, Request: req})
	if err != nil {
		return nil, httpkit.ToRetryable(err)
	}
	return &scheduledTransactionListOutput{Body: toStoredList[apitypes.ScheduledTransactionList](result, readSnapshotBody)}, nil
}
