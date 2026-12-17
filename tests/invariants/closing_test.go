//go:build integration

package invariants

import (
	"context"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"

	"github.com/kumi-blocks/kura/internal/ledger/closing"
	"github.com/kumi-blocks/kura/internal/ledger/command"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
)

const (
	closingDays        = 5
	closingOpsPerDay   = 40
	closingTimezone    = "America/New_York"
	closingHoldPercent = 30
)

// closingFirstDay is three days before New York moves its clocks forward, so one of the days lasts 23 hours.
var closingFirstDay = time.Date(2027, 3, 11, 0, 0, 0, 0, time.UTC)

type scopedStore struct {
	store    closing.Store
	ledgerID ids.UUID
}

func (s scopedStore) RunInTx(ctx context.Context, fn func(ctx context.Context, tx closing.Tx) error) error {
	return s.store.RunInTx(ctx, func(ctx context.Context, tx closing.Tx) error {
		return fn(ctx, scopedTx{Tx: tx, ledgerID: s.ledgerID})
	})
}

type scopedTx struct {
	closing.Tx
	ledgerID ids.UUID
}

func (t scopedTx) ListLedgers(ctx context.Context) ([]closing.Ledger, error) {
	all, err := t.Tx.ListLedgers(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(l closing.Ledger) bool { return l.ID != t.ledgerID }), nil
}

type dayTotals struct {
	debits, credits int64
	moved           bool
}

type closingModel struct {
	model
	onHold map[domain.BalanceRef]int64
	days   []map[domain.BalanceRef]dayTotals
	ends   []map[domain.BalanceRef][2]int64
}

func (m *closingModel) record(day int, posting domain.Posting) {
	m.apply(posting)
	for _, leg := range posting.Legs {
		totals := m.days[day][leg.Ref()]
		totals.moved = true
		if leg.Direction == domain.DirectionDebit {
			totals.debits += leg.Amount
		} else {
			totals.credits += leg.Amount
		}
		m.days[day][leg.Ref()] = totals
	}
}

func (m *closingModel) hold(day int, ref domain.BalanceRef, delta int64) {
	m.onHold[ref] += delta
	totals := m.days[day][ref]
	totals.moved = true
	m.days[day][ref] = totals
}

func (m *closingModel) snapshot() {
	end := make(map[domain.BalanceRef][2]int64)
	for ref, posted := range m.balances {
		end[ref] = [2]int64{posted, m.onHold[ref]}
	}
	for ref, onHold := range m.onHold {
		end[ref] = [2]int64{m.balances[ref], onHold}
	}
	m.ends = append(m.ends, end)
}

type closingBook struct {
	book
	loc   *time.Location
	clock *clock.Fake
	hold  holdUseCases
}

func newClosingBook(t *testing.T) closingBook {
	t.Helper()
	loc, err := time.LoadLocation(closingTimezone)
	if err != nil {
		t.Fatal(err)
	}
	b := createBook(t, tenantB, []account{{}, {}, {}, {NormalSide: domain.DirectionDebit}, {AllowOverdraft: true}}, propertyAssets...)
	createdAt, _ := closing.ComputeDayBounds(closingFirstDay, loc)
	err = appDB.InTx(b.context(), func(ctx context.Context, tx pgx.Tx) error {
		_, execErr := tx.Exec(ctx, `UPDATE ledgers SET created_at = $2, timezone = $3 WHERE id = $1`, b.ledgerID, createdAt, closingTimezone)
		return execErr
	})
	if err != nil {
		t.Fatal(err)
	}
	fake := clock.NewFake(createdAt)
	store := bootstrap.NewPostingStore(appDB, postgres.WithMaxAttempts(1))
	return closingBook{book: b, loc: loc, clock: fake, hold: holdUseCases{
		transfer: command.NewCreateTransaction(store, fake),
		create:   command.NewCreateHold(store, fake),
		commit:   command.NewCommitHold(store, fake),
		cancel:   command.NewCancelHold(store, fake),
	}}
}

// listMoments spreads n moments over the day, in order, the first and last close to its bounds.
func (b closingBook) listMoments(rng *rand.Rand, day time.Time, n int) []time.Time {
	startsAt, endsAt := closing.ComputeDayBounds(day, b.loc)
	moments := make([]time.Time, 0, n)
	moments = append(moments, startsAt, endsAt.Add(-time.Microsecond))
	for range n - 2 {
		moments = append(moments, startsAt.Add(time.Duration(rng.Int64N(int64(endsAt.Sub(startsAt))))))
	}
	slices.SortFunc(moments, func(a, b time.Time) int { return a.Compare(b) })
	return moments
}

func (b closingBook) runHoldCycle(t *testing.T, m *closingModel, day int, rng *rand.Rand) {
	t.Helper()
	from := rng.IntN(3)
	payer, payee := b.accounts[from], b.accounts[(from+1+rng.IntN(2))%3]
	ref := domain.BalanceRef{AccountID: payer.ID, Asset: "BRL", Key: domain.DefaultBalanceKey}
	amount := 1 + rng.Int64N(200)
	hold, err := b.hold.placeHold(b.book, payer, amount)
	if err != nil {
		return
	}
	m.hold(day, ref, amount)
	if rng.IntN(2) == 0 {
		if err := b.hold.cancelHold(b.book, hold); err != nil {
			t.Fatalf("cancel: %v", err)
		}
		m.hold(day, ref, -amount)
		return
	}
	take := 1 + rng.Int64N(amount)
	if err := b.hold.commitHold(b.book, hold, payer, payee, take); err != nil {
		t.Fatalf("commit %d of %d: %v", take, amount, err)
	}
	m.hold(day, ref, -amount)
	m.record(day, buildTransfer(b.book, payer, payee, take))
}

func TestRandomDaysCloseBalancedAndMatchTheModel(t *testing.T) {
	b := newClosingBook(t)
	m := &closingModel{model: model{accounts: map[ids.UUID]account{}, balances: map[domain.BalanceRef]int64{}}, onHold: map[domain.BalanceRef]int64{}}
	for _, a := range append([]account{b.funding}, b.accounts...) {
		m.accounts[a.ID] = a
	}
	rng := rand.New(rand.NewPCG(readSeed(t), 43))
	for day := range closingDays {
		m.days = append(m.days, map[domain.BalanceRef]dayTotals{})
		for i, at := range b.listMoments(rng, closing.AddDays(closingFirstDay, day), closingOpsPerDay) {
			b.clock.Set(at)
			switch {
			case day == 0 && i < 3:
				posting := buildTransfer(b.book, b.funding, b.accounts[i], 5000)
				if _, err := b.hold.transfer.Execute(b.context(), command.CreateTransactionInput{IdempotencyKey: ids.NewV7().String(), Posting: posting}); err != nil {
					t.Fatalf("fund: %v", err)
				}
				m.record(day, posting)
			case rng.IntN(100) < closingHoldPercent:
				b.runHoldCycle(t, m, day, rng)
			default:
				posting, _ := generatePosting(rng, b.book, m.model)
				if _, err := b.hold.transfer.Execute(b.context(), command.CreateTransactionInput{IdempotencyKey: ids.NewV7().String(), Posting: posting}); err == nil {
					m.record(day, posting)
				}
			}
		}
		m.snapshot()
	}

	_, lastEnds := closing.ComputeDayBounds(closing.AddDays(closingFirstDay, closingDays-1), b.loc)
	closer := closing.NewCloseDays(scopedStore{store: bootstrap.NewDailyCloseStore(appDB, time.Minute), ledgerID: b.ledgerID}, clock.NewFake(lastEnds), 0)
	out, err := closer.Execute(b.context())
	if err != nil || len(out.Failed) != 0 {
		t.Fatalf("close: %v %v", err, out.Failed)
	}
	if len(out.Closed) != closingDays {
		t.Fatalf("closed %d days, want %d", len(out.Closed), closingDays)
	}
	for day, report := range out.Closed {
		compareCloseWithModel(t, day, report, m)
	}
	compareWithModel(t, b.book, m.model)
	checkInvariants(t, tenantB)
}

func compareCloseWithModel(t *testing.T, day int, report closing.Report, m *closingModel) {
	t.Helper()
	label := closing.FormatDay(report.Day)
	if report.Status != closing.StatusBalanced {
		t.Fatalf("%s is unbalanced: %+v", label, report.Discrepancies)
	}
	if report.TransactionsCount == 0 || len(report.Balances) == 0 {
		t.Fatalf("%s closed no activity: %d transactions, %d balances", label, report.TransactionsCount, len(report.Balances))
	}
	if hours := report.EndsAt.Sub(report.StartsAt).Hours(); label == "2027-03-14" && hours != 23 || label != "2027-03-14" && hours != 24 {
		t.Errorf("%s lasts %v hours", label, hours)
	}
	closed := make(map[domain.BalanceRef]bool)
	for _, balance := range report.Balances {
		closed[balance.Ref] = true
		compareBalanceWithModel(t, label, day, balance, m)
	}
	for ref, totals := range m.days[day] {
		if totals.moved && !closed[ref] {
			t.Errorf("%s %v moved but is not in the close", label, ref)
		}
	}
}

func (m *closingModel) computeNet(balance closing.BalanceClose) int64 {
	if m.accounts[balance.Ref.AccountID].NormalSide == domain.DirectionDebit {
		return balance.Debits - balance.Credits
	}
	return balance.Credits - balance.Debits
}

func compareBalanceWithModel(t *testing.T, label string, day int, balance closing.BalanceClose, m *closingModel) {
	t.Helper()
	want, totals := m.ends[day][balance.Ref], m.days[day][balance.Ref]
	if balance.ClosingPosted != want[0] || balance.ClosingOnHold != want[1] {
		t.Errorf("%s %v closed at %d/%d, model %d/%d", label, balance.Ref, balance.ClosingPosted, balance.ClosingOnHold, want[0], want[1])
	}
	if balance.Debits != totals.debits || balance.Credits != totals.credits {
		t.Errorf("%s %v moved %d/%d, model %d/%d", label, balance.Ref, balance.Debits, balance.Credits, totals.debits, totals.credits)
	}
	if net := m.computeNet(balance); balance.ClosingPosted-balance.OpeningPosted != net {
		t.Errorf("%s %v went from %d to %d, its entries add up to %d", label, balance.Ref, balance.OpeningPosted, balance.ClosingPosted, net)
	}
}
