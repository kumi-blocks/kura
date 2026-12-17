package httpapi

import (
	"context"
	"encoding/json"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/page"

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
	"github.com/kumi-blocks/kura/internal/projection/domain"
	"github.com/kumi-blocks/kura/internal/projection/query"
)

const dayLayout = "2006-01-02"

func (q *QueryRoutes) listDailyCloses(ctx context.Context, in *listDailyClosesInput) (*dailyCloseListOutput, error) {
	req, err := in.ParsePage(page.Filters{
		"ledger_id": in.LedgerID.String(), "from": formatOptionalDay(in.From), "to": formatOptionalDay(in.To),
	})
	if err != nil {
		return nil, err
	}
	filter := domain.DailyCloseFilter{LedgerID: in.LedgerID, From: readOptionalDay(in.From), To: readOptionalDay(in.To)}
	result, err := q.useCases.ListDailyCloses.Execute(ctx, query.ListDailyClosesInput{Filter: filter, Request: req})
	if err != nil {
		return nil, httpkit.ToRetryable(err)
	}
	return &dailyCloseListOutput{Body: toStoredList[apitypes.DailyCloseList](result, readDailyCloseBody)}, nil
}

func (q *QueryRoutes) getDailyClose(ctx context.Context, in *getDailyCloseInput) (*dailyCloseOutput, error) {
	result, err := q.useCases.GetDailyClose.Execute(ctx, query.GetDailyCloseInput{LedgerID: in.LedgerID, Day: in.Day.Time})
	if err != nil {
		return nil, httpkit.ToRetryable(err)
	}
	return &dailyCloseOutput{Body: apitypes.Stored[apitypes.DailyClose](result.Body)}, nil
}

func (q *QueryRoutes) listDailyCloseBalances(ctx context.Context, in *listDailyCloseBalancesInput) (*dailyCloseBalanceListOutput, error) {
	req, err := in.ParsePage(page.Filters{
		"ledger_id": in.LedgerID.String(), "day": in.Day.Format(dayLayout),
		"account_id": formatOptionalID(in.AccountID), "asset": in.Asset,
	})
	if err != nil {
		return nil, err
	}
	filter := domain.DailyCloseBalanceFilter{
		LedgerID: in.LedgerID, Day: in.Day.Time, AccountID: readOptionalID(in.AccountID), Asset: readOptionalString(in.Asset),
	}
	result, err := q.useCases.ListDailyCloseBalances.Execute(ctx, query.ListDailyCloseBalancesInput{Filter: filter, Request: req})
	if err != nil {
		return nil, httpkit.ToRetryable(err)
	}
	return &dailyCloseBalanceListOutput{Body: toStoredList[apitypes.DailyCloseBalanceList](result, readDailyCloseBalanceBody)}, nil
}

func readDailyCloseBody(dailyClose domain.DailyClose) json.RawMessage {
	return dailyClose.Body
}

func readDailyCloseBalanceBody(balance domain.DailyCloseBalance) json.RawMessage {
	return balance.Body
}

func readOptionalDay(day apitypes.Date) *time.Time {
	if day.IsZero() {
		return nil
	}
	return &day.Time
}

func formatOptionalDay(day apitypes.Date) string {
	if day.IsZero() {
		return ""
	}
	return day.Format(dayLayout)
}
