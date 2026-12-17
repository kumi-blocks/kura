//go:build integration

package invariants

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"

	"github.com/kumi-blocks/kura/internal/ledger/command"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
)

const (
	expiryRaces      = 40
	expiryWorkers    = 3
	expiryBatch      = 1000
	restartHolds     = 12
	restartCrashesAt = 5
)

var errCrash = errors.New("process killed")

// expiryClocks puts the deadline between the commit clock and the expiry clock: a commit that locks the hold
// first is still in time, and the worker that locks it first already sees it expired.
type expiryClocks struct {
	create, commit, expire *clock.Fake
	deadline               time.Time
}

func newExpiryClocks() expiryClocks {
	base := time.Now().UTC()
	return expiryClocks{
		create:   clock.NewFake(base),
		commit:   clock.NewFake(base.Add(30 * time.Second)),
		expire:   clock.NewFake(base.Add(2 * time.Minute)),
		deadline: base.Add(time.Minute),
	}
}

func placeExpiringHold(b book, c expiryClocks, a account, amount int64) (domain.Hold, error) {
	store := bootstrap.NewPostingStore(appDB, postgres.WithMaxAttempts(1))
	out, err := command.NewCreateHold(store, c.create).Execute(b.context(), command.CreateHoldInput{IdempotencyKey: ids.NewV7().String(), Request: domain.HoldRequest{
		LedgerID: b.ledgerID, AccountID: a.ID, Asset: "BRL", BalanceKey: domain.DefaultBalanceKey, Amount: amount, ExpiresAt: &c.deadline,
	}})
	return out.Hold, err
}

func countOverdueHolds(t *testing.T, b book, now time.Time) int {
	t.Helper()
	var overdue int
	err := appDB.InTx(b.context(), func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM holds WHERE status = 'pending' AND expires_at <= $1`, now).Scan(&overdue)
	})
	if err != nil {
		t.Fatal(err)
	}
	return overdue
}

func readHoldStatus(t *testing.T, b book, holdID ids.UUID) domain.HoldStatus {
	t.Helper()
	var status string
	err := appDB.InTx(b.context(), func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT status FROM holds WHERE id = $1`, holdID).Scan(&status)
	})
	if err != nil {
		t.Fatal(err)
	}
	return domain.HoldStatus(status)
}

type expiryRace struct {
	b            book
	payer, payee account
	commit       *command.CommitHold
	cancel       *command.CancelHold
	expire       *command.ExpireHolds
	mu           sync.Mutex
	outcomes     map[string]int
}

func (r *expiryRace) record(outcome string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.outcomes[outcome]++
}

// run races one commit or cancel of hold against expiryWorkers expiry runs and returns how many won.
func (r *expiryRace) run(t *testing.T, race int, hold domain.Hold) int64 {
	var settled atomic.Int64
	runConcurrently(expiryWorkers+1, func(worker int) {
		switch {
		case worker > 0:
			time.Sleep(time.Duration(race%8) * time.Millisecond)
			r.record(r.runExpiry(t, hold, &settled))
		case race%2 == 0:
			posting := buildTransfer(r.b, r.payer, r.payee, 60)
			posting.LedgerID = ids.Nil
			_, err := r.commit.Execute(r.b.context(), command.CommitHoldInput{IdempotencyKey: ids.NewV7().String(), HoldID: hold.ID, Posting: posting})
			r.record(settleOutcome(t, "commit", err, &settled))
		default:
			_, err := r.cancel.Execute(r.b.context(), command.CancelHoldInput{IdempotencyKey: ids.NewV7().String(), HoldID: hold.ID})
			r.record(settleOutcome(t, "cancel", err, &settled))
		}
	})
	return settled.Load()
}

func (r *expiryRace) runExpiry(t *testing.T, hold domain.Hold, settled *atomic.Int64) string {
	out, err := r.expire.Execute(r.b.context(), command.ExpireHoldsInput{Limit: expiryBatch})
	if err != nil || len(out.Failed) > 0 {
		t.Errorf("expire: %v %v", err, out.Failed)
	}
	if slices.ContainsFunc(out.Expired, func(h domain.Hold) bool { return h.ID == hold.ID }) {
		settled.Add(1)
		return "expired"
	}
	return "expire_skipped"
}

func TestCommitAndCancelRacingTheExpirySettleEachHoldOnce(t *testing.T) {
	b := createBook(t, tenantA, []account{{}, {}}, "BRL")
	u := newHoldUseCases()
	c := newExpiryClocks()
	fund(t, u.transfer, b, b.accounts[0], expiryRaces*100)
	store := bootstrap.NewPostingStore(appDB, postgres.WithMaxAttempts(1))
	r := &expiryRace{
		b: b, payer: b.accounts[0], payee: b.accounts[1],
		commit: command.NewCommitHold(store, c.commit), cancel: command.NewCancelHold(store, c.commit),
		expire: command.NewExpireHolds(store, c.expire), outcomes: map[string]int{},
	}

	for race := range expiryRaces {
		hold, err := placeExpiringHold(b, c, r.payer, 100)
		if err != nil {
			t.Fatalf("race %d: place hold: %v", race, err)
		}
		if won := r.run(t, race, hold); won != 1 {
			t.Fatalf("race %d: %d settlements won, want 1", race, won)
		}
		if status := readHoldStatus(t, b, hold.ID); status == domain.HoldStatusPending {
			t.Fatalf("race %d: hold still pending", race)
		}
	}
	t.Logf("outcomes: %v", r.outcomes)
	if r.outcomes["expired"] == 0 || r.outcomes["commit_won"]+r.outcomes["cancel_won"] == 0 {
		t.Fatalf("the races never went both ways: %v", r.outcomes)
	}
	if posted, onHold := readPostedAndOnHold(t, b, r.payer); onHold != 0 || posted != expiryRaces*100-int64(r.outcomes["commit_won"])*60 {
		t.Fatalf("payer ended with posted %d and on_hold %d after %d commits", posted, onHold, r.outcomes["commit_won"])
	}
	if overdue := countOverdueHolds(t, b, c.expire.Now()); overdue != 0 {
		t.Fatalf("%d holds pending past their deadline", overdue)
	}
	checkInvariants(t, tenantA)
}

func settleOutcome(t *testing.T, kind string, err error, settled *atomic.Int64) string {
	switch {
	case err == nil:
		settled.Add(1)
		return kind + "_won"
	case errs.HasCode(err, domain.ErrHoldAlreadySettled):
		return kind + "_lost"
	default:
		t.Errorf("%s: unexpected error %v", kind, err)
		return "error"
	}
}

// crashingStore dies right before the commit of its n-th expiry: that transaction rolls back and every
// later call fails, as when the process is killed mid-run.
type crashingStore struct {
	domain.PostingStore
	n       int
	expired int
	crashed bool
}

func (s *crashingStore) RunInTx(ctx context.Context, fn func(ctx context.Context, tx domain.PostingTx) error) error {
	if s.crashed {
		return errCrash
	}
	return s.PostingStore.RunInTx(ctx, func(ctx context.Context, tx domain.PostingTx) error {
		return fn(ctx, crashingTx{PostingTx: tx, store: s})
	})
}

type crashingTx struct {
	domain.PostingTx
	store *crashingStore
}

func (t crashingTx) PublishHoldEvent(ctx context.Context, hold domain.Hold) error {
	if err := t.PostingTx.PublishHoldEvent(ctx, hold); err != nil {
		return err
	}
	t.store.expired++
	if t.store.expired == t.store.n {
		t.store.crashed = true
		return errCrash
	}
	return nil
}

func TestRestartMidExpiryLeavesNoHoldPendingPastItsDeadline(t *testing.T) {
	b := createBook(t, tenantA, []account{{}}, "BRL")
	u := newHoldUseCases()
	c := newExpiryClocks()
	payer := b.accounts[0]
	fund(t, u.transfer, b, payer, restartHolds*100)
	for i := range restartHolds {
		if _, err := placeExpiringHold(b, c, payer, 100); err != nil {
			t.Fatalf("place hold %d: %v", i, err)
		}
	}
	store := bootstrap.NewPostingStore(appDB, postgres.WithMaxAttempts(1))
	crashing := &crashingStore{PostingStore: store, n: restartCrashesAt}

	out, err := command.NewExpireHolds(crashing, c.expire).Execute(b.context(), command.ExpireHoldsInput{Limit: expiryBatch})
	if !errors.Is(err, errCrash) {
		t.Fatalf("crashing run: %v, want the crash", err)
	}
	if len(out.Expired) != restartCrashesAt-1 {
		t.Fatalf("%d holds expired before the crash, want %d", len(out.Expired), restartCrashesAt-1)
	}
	if _, onHold := readPostedAndOnHold(t, b, payer); onHold != int64(restartHolds-restartCrashesAt+1)*100 {
		t.Fatalf("on_hold %d after the crash: the rolled back expiry moved the balance", onHold)
	}
	checkInvariants(t, tenantA)

	out, err = command.NewExpireHolds(store, c.expire).Execute(b.context(), command.ExpireHoldsInput{Limit: expiryBatch})
	if err != nil || len(out.Failed) > 0 {
		t.Fatalf("restarted run: %v %v", err, out.Failed)
	}
	if len(out.Expired) < restartHolds-restartCrashesAt+1 || out.Overdue != 0 {
		t.Fatalf("restarted run expired %d with overdue %s", len(out.Expired), out.Overdue)
	}
	if overdue := countOverdueHolds(t, b, c.expire.Now()); overdue != 0 {
		t.Fatalf("%d holds pending past their deadline after the restart", overdue)
	}
	if posted, onHold := readPostedAndOnHold(t, b, payer); posted != restartHolds*100 || onHold != 0 {
		t.Fatalf("payer ended with posted %d and on_hold %d", posted, onHold)
	}
	checkInvariants(t, tenantA)
}

func TestConcurrentExpiryWorkersReturnEachHoldOnce(t *testing.T) {
	b := createBook(t, tenantA, []account{{}, {}}, "BRL")
	u := newHoldUseCases()
	c := newExpiryClocks()
	for _, a := range b.accounts {
		fund(t, u.transfer, b, a, expiryRaces*10)
		for i := range expiryRaces {
			if _, err := placeExpiringHold(b, c, a, 10); err != nil {
				t.Fatalf("place hold %d: %v", i, err)
			}
		}
	}
	store := bootstrap.NewPostingStore(appDB, postgres.WithMaxAttempts(1))

	var expired atomic.Int64
	runConcurrently(expiryWorkers*2, func(worker int) {
		out, err := command.NewExpireHolds(store, c.expire).Execute(b.context(), command.ExpireHoldsInput{Limit: 7})
		if err != nil || len(out.Failed) > 0 {
			t.Errorf("worker %d: %v %v", worker, err, out.Failed)
		}
		expired.Add(int64(len(out.Expired)))
	})
	out, err := command.NewExpireHolds(store, c.expire).Execute(b.context(), command.ExpireHoldsInput{Limit: expiryBatch})
	if err != nil {
		t.Fatal(err)
	}
	expired.Add(int64(len(out.Expired)))

	if expired.Load() < 2*expiryRaces {
		t.Fatalf("%d holds expired, want at least the %d of this book", expired.Load(), 2*expiryRaces)
	}
	for _, a := range b.accounts {
		if posted, onHold := readPostedAndOnHold(t, b, a); posted != expiryRaces*10 || onHold != 0 {
			t.Fatalf("account %s ended with posted %d and on_hold %d", a.ID, posted, onHold)
		}
	}
	checkInvariants(t, tenantA)
}
