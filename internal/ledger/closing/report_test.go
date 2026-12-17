package closing

import (
	"reflect"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/ledger/domain"
)

var (
	day      = time.Date(2027, 1, 15, 0, 0, 0, 0, time.UTC)
	startsAt = time.Date(2027, 1, 15, 3, 0, 0, 0, time.UTC)
	endsAt   = time.Date(2027, 1, 16, 3, 0, 0, 0, time.UTC)
	ledgerID = parseID("01940000-0000-7000-8000-000000000001")
	payer    = domain.BalanceRef{AccountID: parseID("01940000-0000-7000-8000-00000000000a"), Asset: "BRL", Key: "default"}
	payee    = domain.BalanceRef{AccountID: parseID("01940000-0000-7000-8000-00000000000b"), Asset: "BRL", Key: "default"}
	cash     = domain.BalanceRef{AccountID: parseID("01940000-0000-7000-8000-00000000000c"), Asset: "BRL", Key: "default"}
	dollars  = domain.BalanceRef{AccountID: parseID("01940000-0000-7000-8000-00000000000a"), Asset: "USD", Key: "default"}
)

func buildInput(activity Activity, previous ...Closing) DayInput {
	return DayInput{
		LedgerID: ledgerID, Day: day, Timezone: "America/Sao_Paulo", StartsAt: startsAt, EndsAt: endsAt, ClosedAt: endsAt.Add(5 * time.Minute),
		Activity: activity, Previous: previous,
	}
}

func posted(ref domain.BalanceRef, version, before, after int64) Operation {
	return Operation{Ref: ref, Version: version, PostedBefore: before, PostedAfter: after}
}

func held(ref domain.BalanceRef, version, posted, before, after int64) Operation {
	return Operation{Ref: ref, Version: version, PostedBefore: posted, PostedAfter: posted, OnHoldBefore: before, OnHoldAfter: after}
}

func entry(ref domain.BalanceRef, direction domain.Direction, amount int64) EntryTotal {
	return EntryTotal{Ref: ref, NormalSide: domain.DirectionCredit, Direction: direction, Amount: amount, Count: 1}
}

func noted(ref domain.BalanceRef, direction domain.Direction, amount int64) EntryTotal {
	e := entry(ref, direction, amount)
	e.Noted = true
	return e
}

// cleanDay funds the payer from cash, moves part of it to the payee through a hold and records a noted transfer.
func cleanDay() Activity {
	return Activity{
		TransactionsCount: 4,
		Operations: []Operation{
			posted(payer, 4, 100, 600),
			held(payer, 5, 600, 0, 200),
			{Ref: payer, Version: 6, PostedBefore: 600, PostedAfter: 400, OnHoldBefore: 200, OnHoldAfter: 0},
			posted(payee, 1, 0, 200),
			posted(cash, 8, -100, -600),
		},
		Entries: []EntryTotal{
			entry(payer, domain.DirectionCredit, 500),
			entry(payer, domain.DirectionDebit, 200),
			entry(payee, domain.DirectionCredit, 200),
			{Ref: cash, NormalSide: domain.DirectionCredit, Direction: domain.DirectionDebit, Amount: 500, Count: 1},
			noted(payer, domain.DirectionDebit, 70),
			noted(payee, domain.DirectionCredit, 70),
		},
	}
}

func TestBuildReportOfACleanDay(t *testing.T) {
	report := BuildReport(buildInput(cleanDay(), Closing{Ref: payer, Posted: 100}, Closing{Ref: cash, Posted: -100}))

	if report.Status != StatusBalanced || len(report.Discrepancies) != 0 {
		t.Fatalf("status %s with %+v, want balanced", report.Status, report.Discrepancies)
	}
	if report.TransactionsCount != 4 || report.OperationsCount != 5 {
		t.Fatalf("counts %d transactions %d operations", report.TransactionsCount, report.OperationsCount)
	}
	wantAssets := []AssetTotals{{Asset: "BRL", Debits: 700, Credits: 700, NotedDebits: 70, NotedCredits: 70, EntriesCount: 6}}
	if !reflect.DeepEqual(report.Assets, wantAssets) {
		t.Fatalf("assets %+v, want %+v", report.Assets, wantAssets)
	}
	wantBalances := []BalanceClose{
		{Ref: payer, OpeningPosted: 100, ClosingPosted: 400, Debits: 200, Credits: 500, FirstVersion: 4, LastVersion: 6, OperationsCount: 3},
		{Ref: payee, OpeningPosted: 0, ClosingPosted: 200, Credits: 200, FirstVersion: 1, LastVersion: 1, OperationsCount: 1},
		{Ref: cash, OpeningPosted: -100, ClosingPosted: -600, Debits: 500, FirstVersion: 8, LastVersion: 8, OperationsCount: 1},
	}
	if !reflect.DeepEqual(report.Balances, wantBalances) {
		t.Fatalf("balances\n%+v\nwant\n%+v", report.Balances, wantBalances)
	}
	if report.LedgerID != ledgerID || report.Day != day || report.Timezone != "America/Sao_Paulo" || !report.StartsAt.Equal(startsAt) || !report.EndsAt.Equal(endsAt) {
		t.Fatalf("header %+v", report)
	}
}

func TestBuildReportOrdersOperationsByVersionWhateverTheirInputOrder(t *testing.T) {
	activity := cleanDay()
	ops := activity.Operations
	activity.Operations = []Operation{ops[4], ops[2], ops[3], ops[0], ops[1]}
	report := BuildReport(buildInput(activity, Closing{Ref: payer, Posted: 100}, Closing{Ref: cash, Posted: -100}))
	if report.Status != StatusBalanced || report.Balances[0].ClosingPosted != 400 {
		t.Fatalf("status %s, payer closes at %d", report.Status, report.Balances[0].ClosingPosted)
	}
}

func TestBuildReportOfAnEmptyDay(t *testing.T) {
	report := BuildReport(buildInput(Activity{}))
	if report.Status != StatusBalanced || len(report.Assets) != 0 || len(report.Balances) != 0 || len(report.Discrepancies) != 0 {
		t.Fatalf("empty day %+v", report)
	}
}

func TestBuildReportListsAssetsAndBalancesInOrder(t *testing.T) {
	activity := Activity{
		Operations: []Operation{posted(dollars, 1, 0, 10), posted(cash, 1, 0, -10), held(payee, 1, 0, 0, 5)},
		Entries: []EntryTotal{
			entry(dollars, domain.DirectionCredit, 10),
			{Ref: domain.BalanceRef{AccountID: cash.AccountID, Asset: "USD", Key: "default"}, NormalSide: domain.DirectionCredit, Direction: domain.DirectionDebit, Amount: 10, Count: 1},
			entry(cash, domain.DirectionDebit, 10),
		},
	}
	report := BuildReport(buildInput(activity))
	if len(report.Assets) != 2 || report.Assets[0].Asset != "BRL" || report.Assets[1].Asset != "USD" {
		t.Fatalf("assets %+v", report.Assets)
	}
	order := make([]domain.BalanceRef, 0, len(report.Balances))
	for _, b := range report.Balances {
		order = append(order, b.Ref)
	}
	if want := []domain.BalanceRef{dollars, payee, cash}; !reflect.DeepEqual(order, want) {
		t.Fatalf("balances in order %v, want %v", order, want)
	}
}

func expectDiscrepancies(t *testing.T, report Report, want ...Discrepancy) {
	t.Helper()
	if report.Status != StatusUnbalanced {
		t.Fatalf("status %s, want unbalanced", report.Status)
	}
	got := make([]Discrepancy, 0, len(report.Discrepancies))
	for _, d := range report.Discrepancies {
		d.Detail = ""
		got = append(got, d)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("discrepancies\n%+v\nwant\n%+v", got, want)
	}
	for _, d := range report.Discrepancies {
		if d.Detail == "" {
			t.Fatalf("discrepancy %+v has no detail", d)
		}
	}
}

func ref(r domain.BalanceRef) *domain.BalanceRef { return &r }

func TestBuildReportFindsAZeroSumBreak(t *testing.T) {
	activity := cleanDay()
	activity.Entries[3].Amount = 499
	activity.Entries[4].Amount = 71
	activity.Operations[4].PostedAfter = -599
	report := BuildReport(buildInput(activity, Closing{Ref: payer, Posted: 100}, Closing{Ref: cash, Posted: -100}))
	expectDiscrepancies(t, report,
		Discrepancy{Check: CheckZeroSum, Asset: "BRL", Expected: "699", Actual: "700"},
		Discrepancy{Check: CheckZeroSum, Asset: "BRL", Expected: "71", Actual: "70"},
	)
}

func TestBuildReportFindsEntriesThatDoNotMatchTheOperations(t *testing.T) {
	activity := cleanDay()
	activity.Operations[3].PostedAfter = 250
	credited := domain.BalanceRef{AccountID: parseID("01940000-0000-7000-8000-00000000000d"), Asset: "BRL", Key: "default"}
	debited := domain.BalanceRef{AccountID: parseID("01940000-0000-7000-8000-00000000000e"), Asset: "BRL", Key: "default"}
	activity.Entries = append(activity.Entries, entry(credited, domain.DirectionCredit, 30), entry(debited, domain.DirectionDebit, 30))
	report := BuildReport(buildInput(activity, Closing{Ref: payer, Posted: 100}, Closing{Ref: cash, Posted: -100}))
	expectDiscrepancies(t, report,
		Discrepancy{Check: CheckEntriesMatchOperations, Asset: "BRL", Ref: ref(payee), Expected: "200", Actual: "250"},
		Discrepancy{Check: CheckEntriesMatchOperations, Asset: "BRL", Ref: ref(credited), Expected: "30", Actual: "0"},
		Discrepancy{Check: CheckEntriesMatchOperations, Asset: "BRL", Ref: ref(debited), Expected: "-30", Actual: "0"},
	)
	if len(report.Balances) != 3 {
		t.Fatalf("a balance without operations got a row: %+v", report.Balances)
	}
}

func TestBuildReportFindsABrokenVersionChain(t *testing.T) {
	activity := cleanDay()
	activity.Operations[2].Version = 7
	activity.Operations[2].PostedBefore = 610
	activity.Operations[2].PostedAfter = 410
	activity.Operations[2].OnHoldBefore = 150
	report := BuildReport(buildInput(activity, Closing{Ref: payer, Posted: 100}, Closing{Ref: cash, Posted: -100}))
	expectDiscrepancies(t, report,
		Discrepancy{Check: CheckVersionChain, Asset: "BRL", Ref: ref(payer), Expected: "6", Actual: "7"},
		Discrepancy{Check: CheckVersionChain, Asset: "BRL", Ref: ref(payer), Expected: "600", Actual: "610"},
		Discrepancy{Check: CheckVersionChain, Asset: "BRL", Ref: ref(payer), Expected: "200", Actual: "150"},
	)
}

func TestBuildReportFindsARepeatedVersion(t *testing.T) {
	activity := Activity{
		Operations: []Operation{held(payer, 3, 0, 0, 10), held(payer, 3, 0, 10, 20)},
	}
	report := BuildReport(buildInput(activity))
	expectDiscrepancies(t, report, Discrepancy{Check: CheckVersionChain, Asset: "BRL", Ref: ref(payer), Expected: "4", Actual: "3"})
}

func TestBuildReportFindsAnOpeningAwayFromThePreviousClose(t *testing.T) {
	report := BuildReport(buildInput(cleanDay(), Closing{Ref: payer, Posted: 90, OnHold: 5}))
	expectDiscrepancies(t, report,
		Discrepancy{Check: CheckOpeningMatchesPreviousClose, Asset: "BRL", Ref: ref(payer), Expected: "90", Actual: "100"},
		Discrepancy{Check: CheckOpeningMatchesPreviousClose, Asset: "BRL", Ref: ref(payer), Expected: "5", Actual: "0"},
		Discrepancy{Check: CheckOpeningMatchesPreviousClose, Asset: "BRL", Ref: ref(cash), Expected: "0", Actual: "-100"},
	)
}

func parseID(s string) ids.UUID {
	id, err := ids.Parse(s)
	if err != nil {
		panic(err)
	}
	return id
}
