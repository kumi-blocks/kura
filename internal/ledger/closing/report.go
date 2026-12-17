// Package closing closes each day of each ledger from the source of truth and checks it (ADR-0026).
package closing

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/money"

	"github.com/kumi-blocks/kura/internal/ledger/domain"
)

type Status string

const (
	StatusBalanced   Status = "balanced"
	StatusUnbalanced Status = "unbalanced"
)

type Check string

const (
	CheckZeroSum                     Check = "zero_sum"
	CheckEntriesMatchOperations      Check = "entries_match_operations"
	CheckVersionChain                Check = "version_chain"
	CheckOpeningMatchesPreviousClose Check = "opening_matches_previous_close"
)

// Operation is one change of one balance on the day.
type Operation struct {
	Ref          domain.BalanceRef
	Version      int64
	PostedBefore int64
	PostedAfter  int64
	OnHoldBefore int64
	OnHoldAfter  int64
}

// EntryTotal adds up the entries of the day of one balance in one direction, noted or not.
type EntryTotal struct {
	Ref        domain.BalanceRef
	NormalSide domain.Direction
	Direction  domain.Direction
	Noted      bool
	Amount     int64
	Count      int64
}

// Activity is what the ledger did on the day.
type Activity struct {
	TransactionsCount int64
	Operations        []Operation
	Entries           []EntryTotal
}

// Closing is where a balance ended on the last day it was closed.
type Closing struct {
	Ref    domain.BalanceRef
	Posted int64
	OnHold int64
}

type DayInput struct {
	LedgerID ids.UUID
	Day      time.Time
	Timezone string
	StartsAt time.Time
	EndsAt   time.Time
	ClosedAt time.Time
	Activity Activity
	Previous []Closing
}

type AssetTotals struct {
	Asset        money.Asset
	Debits       int64
	Credits      int64
	NotedDebits  int64
	NotedCredits int64
	EntriesCount int64
}

type BalanceClose struct {
	Ref             domain.BalanceRef
	OpeningPosted   int64
	OpeningOnHold   int64
	ClosingPosted   int64
	ClosingOnHold   int64
	Debits          int64
	Credits         int64
	FirstVersion    int64
	LastVersion     int64
	OperationsCount int64
}

type Discrepancy struct {
	Check    Check
	Asset    money.Asset
	Ref      *domain.BalanceRef
	Expected string
	Actual   string
	Detail   string
}

type Report struct {
	LedgerID          ids.UUID
	Day               time.Time
	Timezone          string
	StartsAt          time.Time
	EndsAt            time.Time
	ClosedAt          time.Time
	Status            Status
	TransactionsCount int64
	OperationsCount   int64
	Assets            []AssetTotals
	Balances          []BalanceClose
	Discrepancies     []Discrepancy
}

// BuildReport computes the close of one day and runs its checks.
func BuildReport(in DayInput) Report {
	report := Report{
		LedgerID: in.LedgerID, Day: in.Day, Timezone: in.Timezone, StartsAt: in.StartsAt, EndsAt: in.EndsAt, ClosedAt: in.ClosedAt,
		TransactionsCount: in.Activity.TransactionsCount, OperationsCount: int64(len(in.Activity.Operations)),
	}
	chains := groupOperations(in.Activity.Operations)
	posted := sumPostedEntries(in.Activity.Entries)
	previous := make(map[domain.BalanceRef]Closing, len(in.Previous))
	for _, c := range in.Previous {
		previous[c.Ref] = c
	}
	report.Assets = sumAssets(in.Activity)
	for _, asset := range report.Assets {
		report.Discrepancies = append(report.Discrepancies, checkZeroSum(asset)...)
	}
	for _, ref := range listRefs(chains, posted) {
		chain := chains[ref]
		report.Discrepancies = append(report.Discrepancies, checkEntriesMatchOperations(ref, posted[ref].signed, chain)...)
		if len(chain) == 0 {
			continue
		}
		report.Discrepancies = append(report.Discrepancies, checkVersionChain(ref, chain)...)
		report.Discrepancies = append(report.Discrepancies, checkOpening(ref, chain[0], previous[ref])...)
		report.Balances = append(report.Balances, buildBalanceClose(ref, chain, posted[ref]))
	}
	report.Status = StatusBalanced
	if len(report.Discrepancies) > 0 {
		report.Status = StatusUnbalanced
	}
	return report
}

func groupOperations(operations []Operation) map[domain.BalanceRef][]Operation {
	chains := map[domain.BalanceRef][]Operation{}
	for _, o := range operations {
		chains[o.Ref] = append(chains[o.Ref], o)
	}
	for _, chain := range chains {
		slices.SortStableFunc(chain, func(a, b Operation) int { return cmp.Compare(a.Version, b.Version) })
	}
	return chains
}

// postedEntries adds up the entries of one balance that moved it; signed is positive on the account's normal side.
type postedEntries struct {
	debits, credits, signed int64
}

func sumPostedEntries(entries []EntryTotal) map[domain.BalanceRef]postedEntries {
	totals := map[domain.BalanceRef]postedEntries{}
	for _, e := range entries {
		if e.Noted {
			continue
		}
		t := totals[e.Ref]
		if e.Direction == domain.DirectionDebit {
			t.debits += e.Amount
		} else {
			t.credits += e.Amount
		}
		if e.Direction == e.NormalSide {
			t.signed += e.Amount
		} else {
			t.signed -= e.Amount
		}
		totals[e.Ref] = t
	}
	return totals
}

func sumAssets(activity Activity) []AssetTotals {
	totals := map[money.Asset]*AssetTotals{}
	readTotals := func(asset money.Asset) *AssetTotals {
		if totals[asset] == nil {
			totals[asset] = &AssetTotals{Asset: asset}
		}
		return totals[asset]
	}
	for _, o := range activity.Operations {
		readTotals(o.Ref.Asset)
	}
	for _, e := range activity.Entries {
		t := readTotals(e.Ref.Asset)
		t.EntriesCount += e.Count
		switch {
		case e.Noted && e.Direction == domain.DirectionDebit:
			t.NotedDebits += e.Amount
		case e.Noted:
			t.NotedCredits += e.Amount
		case e.Direction == domain.DirectionDebit:
			t.Debits += e.Amount
		default:
			t.Credits += e.Amount
		}
	}
	out := make([]AssetTotals, 0, len(totals))
	for _, t := range totals {
		out = append(out, *t)
	}
	slices.SortFunc(out, func(a, b AssetTotals) int { return cmp.Compare(a.Asset, b.Asset) })
	return out
}

func listRefs(chains map[domain.BalanceRef][]Operation, posted map[domain.BalanceRef]postedEntries) []domain.BalanceRef {
	refs := make([]domain.BalanceRef, 0, len(chains))
	for ref := range chains {
		refs = append(refs, ref)
	}
	for ref := range posted {
		if _, ok := chains[ref]; !ok {
			refs = append(refs, ref)
		}
	}
	slices.SortFunc(refs, CompareRefs)
	return refs
}

// CompareRefs orders balances by account, asset and key, the order the read model lists them in.
func CompareRefs(a, b domain.BalanceRef) int {
	return cmp.Or(
		slices.Compare(a.AccountID[:], b.AccountID[:]),
		cmp.Compare(a.Asset, b.Asset),
		cmp.Compare(a.Key, b.Key),
	)
}

func checkZeroSum(t AssetTotals) []Discrepancy {
	var out []Discrepancy
	if t.Debits != t.Credits {
		out = append(out, Discrepancy{
			Check: CheckZeroSum, Asset: t.Asset, Expected: formatAmount(t.Debits), Actual: formatAmount(t.Credits),
			Detail: "credits of the posted entries differ from their debits",
		})
	}
	if t.NotedDebits != t.NotedCredits {
		out = append(out, Discrepancy{
			Check: CheckZeroSum, Asset: t.Asset, Expected: formatAmount(t.NotedDebits), Actual: formatAmount(t.NotedCredits),
			Detail: "credits of the noted entries differ from their debits",
		})
	}
	return out
}

func checkEntriesMatchOperations(ref domain.BalanceRef, entries int64, chain []Operation) []Discrepancy {
	var change int64
	for _, o := range chain {
		change += o.PostedAfter - o.PostedBefore
	}
	if change == entries {
		return nil
	}
	return []Discrepancy{newBalanceDiscrepancy(CheckEntriesMatchOperations, ref, entries, change,
		fmt.Sprintf("the posted entries add up to %d, the operations change posted by %d", entries, change))}
}

func checkVersionChain(ref domain.BalanceRef, chain []Operation) []Discrepancy {
	var out []Discrepancy
	for i := 1; i < len(chain); i++ {
		prev, cur := chain[i-1], chain[i]
		if cur.Version != prev.Version+1 {
			out = append(out, newBalanceDiscrepancy(CheckVersionChain, ref, prev.Version+1, cur.Version,
				fmt.Sprintf("version %d follows version %d", cur.Version, prev.Version)))
		}
		if cur.PostedBefore != prev.PostedAfter {
			out = append(out, newBalanceDiscrepancy(CheckVersionChain, ref, prev.PostedAfter, cur.PostedBefore,
				fmt.Sprintf("posted of version %d does not start where version %d ended", cur.Version, prev.Version)))
		}
		if cur.OnHoldBefore != prev.OnHoldAfter {
			out = append(out, newBalanceDiscrepancy(CheckVersionChain, ref, prev.OnHoldAfter, cur.OnHoldBefore,
				fmt.Sprintf("on_hold of version %d does not start where version %d ended", cur.Version, prev.Version)))
		}
	}
	return out
}

func checkOpening(ref domain.BalanceRef, first Operation, previous Closing) []Discrepancy {
	var out []Discrepancy
	if first.PostedBefore != previous.Posted {
		out = append(out, newBalanceDiscrepancy(CheckOpeningMatchesPreviousClose, ref, previous.Posted, first.PostedBefore,
			"posted opens away from the previous close"))
	}
	if first.OnHoldBefore != previous.OnHold {
		out = append(out, newBalanceDiscrepancy(CheckOpeningMatchesPreviousClose, ref, previous.OnHold, first.OnHoldBefore,
			"on_hold opens away from the previous close"))
	}
	return out
}

func newBalanceDiscrepancy(check Check, ref domain.BalanceRef, expected, actual int64, detail string) Discrepancy {
	return Discrepancy{
		Check: check, Asset: ref.Asset, Ref: &ref, Expected: formatAmount(expected), Actual: formatAmount(actual), Detail: detail,
	}
}

func buildBalanceClose(ref domain.BalanceRef, chain []Operation, posted postedEntries) BalanceClose {
	first, last := chain[0], chain[len(chain)-1]
	return BalanceClose{
		Ref: ref, OpeningPosted: first.PostedBefore, OpeningOnHold: first.OnHoldBefore,
		ClosingPosted: last.PostedAfter, ClosingOnHold: last.OnHoldAfter, Debits: posted.debits, Credits: posted.credits,
		FirstVersion: first.Version, LastVersion: last.Version, OperationsCount: int64(len(chain)),
	}
}

func formatAmount(amount int64) string {
	return strconv.FormatInt(amount, 10)
}
