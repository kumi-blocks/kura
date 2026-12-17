package query

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/page"

	"github.com/kumi-blocks/kura/internal/projection/domain"
)

type GetScheduledTransactionInput struct {
	ID         ids.UUID
	MinVersion *int64
}

type GetScheduledTransaction struct {
	readModel domain.ScheduledTransactionReadModel
}

func NewGetScheduledTransaction(readModel domain.ScheduledTransactionReadModel) *GetScheduledTransaction {
	return &GetScheduledTransaction{readModel: readModel}
}

func (uc *GetScheduledTransaction) Execute(ctx context.Context, in GetScheduledTransactionInput) (domain.Snapshot, error) {
	return readSnapshot(ctx, "get_scheduled_transaction", in.MinVersion, func(ctx context.Context) (domain.Snapshot, error) {
		return uc.readModel.GetScheduledTransaction(ctx, in.ID)
	})
}

type ListScheduledTransactionsInput struct {
	Filter  domain.ScheduledTransactionFilter
	Request page.Request
}

type ListScheduledTransactions struct {
	readModel domain.ScheduledTransactionReadModel
}

func NewListScheduledTransactions(readModel domain.ScheduledTransactionReadModel) *ListScheduledTransactions {
	return &ListScheduledTransactions{readModel: readModel}
}

func (uc *ListScheduledTransactions) Execute(ctx context.Context, in ListScheduledTransactionsInput) (page.Page[domain.Snapshot], error) {
	return listSnapshots(ctx, "list_scheduled_transactions", in.Request, cursorOfID, func(ctx context.Context) ([]domain.Snapshot, error) {
		return uc.readModel.ListScheduledTransactions(ctx, in.Filter, in.Request)
	})
}
