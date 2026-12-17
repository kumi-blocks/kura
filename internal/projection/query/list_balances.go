package query

import (
	"context"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/page"

	"github.com/kumi-blocks/kura/internal/projection/domain"
)

type ListBalancesInput struct {
	AccountID ids.UUID
	At        *time.Time
	Request   page.Request
}

type ListBalances struct {
	readModel domain.ReadModel
}

func NewListBalances(readModel domain.ReadModel) *ListBalances {
	return &ListBalances{readModel: readModel}
}

func (uc *ListBalances) Execute(ctx context.Context, in ListBalancesInput) (result page.Page[domain.Balance], err error) {
	ctx, span := startQuerySpan(ctx, "list_balances")
	defer func() { endQuerySpan(span, err) }()

	items, err := uc.readModel.ListBalances(ctx, in.AccountID, in.At, in.Request)
	if err != nil {
		return page.Page[domain.Balance]{}, err
	}
	return page.Build(items, in.Request, cursorOfBalance), nil
}

func cursorOfBalance(item domain.Balance) page.Cursor {
	return page.Cursor{Key: domain.BuildBalanceCursorKey(item), ID: item.AccountID}
}
