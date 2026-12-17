//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/page"

	projectionpg "github.com/kumi-blocks/kura/internal/projection/adapters/postgres"
	"github.com/kumi-blocks/kura/internal/projection/domain"
)

func buildClosedBalancesPart(ledger ids.UUID, day time.Time, part, parts int64, refs ...domain.BalanceRef) domain.DailyCloseBalancesPart {
	balances := make([]domain.DailyCloseBalance, 0, len(refs))
	for _, ref := range refs {
		balances = append(balances, domain.DailyCloseBalance{BalanceRef: ref, Body: json.RawMessage(`{"asset":"` + ref.Asset + `"}`)})
	}
	return domain.DailyCloseBalancesPart{LedgerID: ledger, Day: day, Part: part, Parts: parts, Balances: balances}
}

func expectDailyCloseHidden(ctx context.Context, t *testing.T, store *projectionpg.Store, ledger ids.UUID, day time.Time) {
	t.Helper()
	if _, err := store.GetDailyClose(ctx, ledger, day); !errs.HasCode(err, errs.NotFound) {
		t.Fatalf("an incomplete close is served: %v", err)
	}
	closes, err := store.ListDailyCloses(ctx, domain.DailyCloseFilter{LedgerID: ledger}, page.Request{Limit: 10})
	if err != nil || len(closes) != 0 {
		t.Fatalf("an incomplete close is listed: %v %v", closes, err)
	}
}

func TestProjectedDailyCloseIsServedOnlyOnceEveryPartArrivedInAnyOrder(t *testing.T) {
	store, ctx := newProjectionStore(t)
	ledger := ids.NewV7()
	day := time.Date(2027, 1, 15, 0, 0, 0, 0, time.UTC)
	a, b := ids.NewV7(), ids.NewV7()
	if b.String() < a.String() {
		a, b = b, a
	}
	refs := []domain.BalanceRef{
		{AccountID: b, Asset: "BRL", BalanceKey: "default"},
		{AccountID: a, Asset: "USD", BalanceKey: "default"},
		{AccountID: a, Asset: "BRL", BalanceKey: "pix"},
		{AccountID: a, Asset: "BRL", BalanceKey: "default"},
	}
	summary := domain.DailyClose{LedgerID: ledger, Day: day, Parts: 2, Body: json.RawMessage(`{"day":"2027-01-15"}`)}

	if err := store.SaveDailyCloseBalances(ctx, buildClosedBalancesPart(ledger, day, 2, 2, refs[2:]...)); err != nil {
		t.Fatal(err)
	}
	expectDailyCloseHidden(ctx, t, store, ledger, day)
	if err := store.SaveDailyClose(ctx, summary); err != nil {
		t.Fatal(err)
	}
	expectDailyCloseHidden(ctx, t, store, ledger, day)
	for range 2 {
		if err := store.SaveDailyCloseBalances(ctx, buildClosedBalancesPart(ledger, day, 1, 2, refs[:2]...)); err != nil {
			t.Fatal(err)
		}
		if err := store.SaveDailyClose(ctx, domain.DailyClose{LedgerID: ledger, Day: day, Parts: 2, Body: json.RawMessage(`{"day":"changed"}`)}); err != nil {
			t.Fatal(err)
		}
	}

	served, err := store.GetDailyClose(ctx, ledger, day)
	if err != nil || !strings.Contains(string(served.Body), "2027-01-15") {
		t.Fatalf("served %s, %v", served.Body, err)
	}
	expectClosedBalancesOrdered(ctx, t, store, ledger, day, a, refs)
}

func expectClosedBalancesOrdered(ctx context.Context, t *testing.T, store *projectionpg.Store, ledger ids.UUID, day time.Time, a ids.UUID, refs []domain.BalanceRef) {
	t.Helper()
	balances, err := store.ListDailyCloseBalances(ctx, domain.DailyCloseBalanceFilter{LedgerID: ledger, Day: day}, page.Request{Limit: 10})
	if err != nil || len(balances) != 4 {
		t.Fatalf("balances %+v, %v", balances, err)
	}
	want := []domain.BalanceRef{refs[3], refs[2], refs[1], refs[0]}
	for i, balance := range balances {
		if balance.BalanceRef != want[i] {
			t.Fatalf("balance %d is %+v, want %+v", i, balance.BalanceRef, want[i])
		}
	}
	usd := "USD"
	filtered, err := store.ListDailyCloseBalances(ctx, domain.DailyCloseBalanceFilter{LedgerID: ledger, Day: day, AccountID: &a, Asset: &usd}, page.Request{Limit: 10})
	if err != nil || len(filtered) != 1 || filtered[0].BalanceRef != refs[1] {
		t.Fatalf("filtered %+v, %v", filtered, err)
	}
	after := page.Cursor{Key: domain.BuildDailyCloseBalanceCursorKey(balances[1]), ID: balances[1].AccountID}
	rest, err := store.ListDailyCloseBalances(ctx, domain.DailyCloseBalanceFilter{LedgerID: ledger, Day: day}, page.Request{Limit: 10, After: &after})
	if err != nil || len(rest) != 2 || rest[0].BalanceRef != refs[1] {
		t.Fatalf("after the cursor %+v, %v", rest, err)
	}
}

func TestProjectedDailyClosesAreListedNewestFirstWithinTheirRange(t *testing.T) {
	store, ctx := newProjectionStore(t)
	ledger := ids.NewV7()
	first := time.Date(2027, 1, 10, 0, 0, 0, 0, time.UTC)
	for i := range 4 {
		day := first.AddDate(0, 0, i)
		if err := store.SaveDailyClose(ctx, domain.DailyClose{LedgerID: ledger, Day: day, Body: json.RawMessage(`{}`)}); err != nil {
			t.Fatal(err)
		}
	}
	from, to := first.AddDate(0, 0, 1), first.AddDate(0, 0, 2)
	closes, err := store.ListDailyCloses(ctx, domain.DailyCloseFilter{LedgerID: ledger, From: &from, To: &to}, page.Request{Limit: 10})
	if err != nil || len(closes) != 2 || !closes[0].Day.Equal(to) || !closes[1].Day.Equal(from) {
		t.Fatalf("closes %+v, %v", closes, err)
	}
	after := page.Cursor{Key: to.Format("2006-01-02")}
	older, err := store.ListDailyCloses(ctx, domain.DailyCloseFilter{LedgerID: ledger}, page.Request{Limit: 10, After: &after})
	if err != nil || len(older) != 2 || !older[0].Day.Equal(from) || !older[1].Day.Equal(first) {
		t.Fatalf("older %+v, %v", older, err)
	}
}
