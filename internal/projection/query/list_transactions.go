package query

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/page"

	"github.com/kumi-blocks/kura/internal/projection/domain"
)

type ListTransactionsInput struct {
	Filter  domain.TransactionFilter
	Request page.Request
}

type ListTransactions struct {
	readModel domain.ReadModel
}

func NewListTransactions(readModel domain.ReadModel) *ListTransactions {
	return &ListTransactions{readModel: readModel}
}

func (uc *ListTransactions) Execute(ctx context.Context, in ListTransactionsInput) (result page.Page[domain.Transaction], err error) {
	ctx, span := startQuerySpan(ctx, "list_transactions")
	defer func() { endQuerySpan(span, err) }()

	items, err := uc.readModel.ListTransactions(ctx, in.Filter, in.Request)
	if err != nil {
		return page.Page[domain.Transaction]{}, err
	}
	return page.Build(items, in.Request, cursorOfTransaction), nil
}

func cursorOfTransaction(item domain.Transaction) page.Cursor {
	return page.Cursor{ID: item.ID}
}
