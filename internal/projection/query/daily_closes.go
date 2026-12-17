package query

import (
	"context"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/page"

	"github.com/kumi-blocks/kura/internal/projection/domain"
)

const dayLayout = "2006-01-02"

type GetDailyCloseInput struct {
	LedgerID ids.UUID
	Day      time.Time
}

type GetDailyClose struct {
	readModel domain.DailyCloseReadModel
}

func NewGetDailyClose(readModel domain.DailyCloseReadModel) *GetDailyClose {
	return &GetDailyClose{readModel: readModel}
}

// Execute answers the close of one day, which exists only once its summary and every part are projected.
func (uc *GetDailyClose) Execute(ctx context.Context, in GetDailyCloseInput) (result domain.DailyClose, err error) {
	ctx, span := startQuerySpan(ctx, "get_daily_close")
	defer func() { endQuerySpan(span, err) }()

	return uc.readModel.GetDailyClose(ctx, in.LedgerID, in.Day)
}

type ListDailyClosesInput struct {
	Filter  domain.DailyCloseFilter
	Request page.Request
}

type ListDailyCloses struct {
	readModel domain.DailyCloseReadModel
}

func NewListDailyCloses(readModel domain.DailyCloseReadModel) *ListDailyCloses {
	return &ListDailyCloses{readModel: readModel}
}

func (uc *ListDailyCloses) Execute(ctx context.Context, in ListDailyClosesInput) (result page.Page[domain.DailyClose], err error) {
	ctx, span := startQuerySpan(ctx, "list_daily_closes")
	defer func() { endQuerySpan(span, err) }()

	items, err := uc.readModel.ListDailyCloses(ctx, in.Filter, in.Request)
	if err != nil {
		return page.Page[domain.DailyClose]{}, err
	}
	return page.Build(items, in.Request, cursorOfDailyClose), nil
}

func cursorOfDailyClose(item domain.DailyClose) page.Cursor {
	return page.Cursor{Key: item.Day.Format(dayLayout)}
}

type ListDailyCloseBalancesInput struct {
	Filter  domain.DailyCloseBalanceFilter
	Request page.Request
}

type ListDailyCloseBalances struct {
	readModel domain.DailyCloseReadModel
}

func NewListDailyCloseBalances(readModel domain.DailyCloseReadModel) *ListDailyCloseBalances {
	return &ListDailyCloseBalances{readModel: readModel}
}

// Execute lists the balances of a closed day; a day not closed, or not fully projected yet, is not found.
func (uc *ListDailyCloseBalances) Execute(ctx context.Context, in ListDailyCloseBalancesInput) (result page.Page[domain.DailyCloseBalance], err error) {
	ctx, span := startQuerySpan(ctx, "list_daily_close_balances")
	defer func() { endQuerySpan(span, err) }()

	if _, err = uc.readModel.GetDailyClose(ctx, in.Filter.LedgerID, in.Filter.Day); err != nil {
		return page.Page[domain.DailyCloseBalance]{}, err
	}
	items, err := uc.readModel.ListDailyCloseBalances(ctx, in.Filter, in.Request)
	if err != nil {
		return page.Page[domain.DailyCloseBalance]{}, err
	}
	return page.Build(items, in.Request, cursorOfDailyCloseBalance), nil
}

func cursorOfDailyCloseBalance(item domain.DailyCloseBalance) page.Cursor {
	return page.Cursor{Key: domain.BuildDailyCloseBalanceCursorKey(item), ID: item.AccountID}
}
