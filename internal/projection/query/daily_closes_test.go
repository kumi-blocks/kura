package query

import (
	"context"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/page"

	"github.com/kumi-blocks/kura/internal/projection/domain"
)

type fakeDailyCloses struct {
	closes   []domain.DailyClose
	balances []domain.DailyCloseBalance
	listed   bool
}

func (f *fakeDailyCloses) GetDailyClose(_ context.Context, ledgerID ids.UUID, day time.Time) (domain.DailyClose, error) {
	for _, c := range f.closes {
		if c.LedgerID == ledgerID && c.Day.Equal(day) {
			return c, nil
		}
	}
	return domain.DailyClose{}, errs.New(errs.NotFound, "missing")
}

func (f *fakeDailyCloses) ListDailyCloses(context.Context, domain.DailyCloseFilter, page.Request) ([]domain.DailyClose, error) {
	return f.closes, nil
}

func (f *fakeDailyCloses) ListDailyCloseBalances(context.Context, domain.DailyCloseBalanceFilter, page.Request) ([]domain.DailyCloseBalance, error) {
	f.listed = true
	return f.balances, nil
}

var (
	closedLedger = ids.NewV7()
	closedDay    = time.Date(2027, 1, 15, 0, 0, 0, 0, time.UTC)
)

func TestListDailyClosesPagesByDay(t *testing.T) {
	readModel := &fakeDailyCloses{closes: []domain.DailyClose{
		{LedgerID: closedLedger, Day: closedDay}, {LedgerID: closedLedger, Day: closedDay.AddDate(0, 0, -1)},
	}}
	result, err := NewListDailyCloses(readModel).Execute(context.Background(), ListDailyClosesInput{Request: page.Request{Limit: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || !result.HasMore {
		t.Fatalf("page %+v", result)
	}
	cursor, err := page.DecodeCursor(result.NextCursor, "")
	if err != nil || cursor.Key != "2027-01-15" {
		t.Fatalf("cursor %+v, %v", cursor, err)
	}
}

func TestListDailyCloseBalancesNeedsTheCloseProjected(t *testing.T) {
	account := ids.NewV7()
	readModel := &fakeDailyCloses{balances: []domain.DailyCloseBalance{
		{BalanceRef: domain.BalanceRef{AccountID: account, Asset: "BRL", BalanceKey: "default"}},
		{BalanceRef: domain.BalanceRef{AccountID: account, Asset: "USD", BalanceKey: "default"}},
	}}
	list := NewListDailyCloseBalances(readModel)
	in := ListDailyCloseBalancesInput{Filter: domain.DailyCloseBalanceFilter{LedgerID: closedLedger, Day: closedDay}, Request: page.Request{Limit: 1}}

	if _, err := list.Execute(context.Background(), in); !errs.HasCode(err, errs.NotFound) || readModel.listed {
		t.Fatalf("before the close: %v, listed %v", err, readModel.listed)
	}

	readModel.closes = []domain.DailyClose{{LedgerID: closedLedger, Day: closedDay}}
	result, err := list.Execute(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	cursor, err := page.DecodeCursor(result.NextCursor, "")
	if err != nil || cursor.Key != "BRL default" || cursor.ID != account {
		t.Fatalf("cursor %+v, %v", cursor, err)
	}
}

func TestGetDailyCloseAnswersNotFoundForADayNotClosed(t *testing.T) {
	readModel := &fakeDailyCloses{closes: []domain.DailyClose{{LedgerID: closedLedger, Day: closedDay, Body: []byte(`{}`)}}}
	get := NewGetDailyClose(readModel)
	if _, err := get.Execute(context.Background(), GetDailyCloseInput{LedgerID: closedLedger, Day: closedDay.AddDate(0, 0, 1)}); !errs.HasCode(err, errs.NotFound) {
		t.Fatalf("want not found, got %v", err)
	}
	if got, err := get.Execute(context.Background(), GetDailyCloseInput{LedgerID: closedLedger, Day: closedDay}); err != nil || string(got.Body) != `{}` {
		t.Fatalf("got %+v, %v", got, err)
	}
}
