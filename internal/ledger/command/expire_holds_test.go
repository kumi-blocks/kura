package command

import (
	"context"
	"testing"
	"time"

	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

func (f holdFixture) placeExpiringHold(t *testing.T, amount int64, after time.Duration) domain.Hold {
	t.Helper()
	expiresAt := holdNow.Add(after)
	return f.placeHold(t, amount, &expiresAt)
}

func (f holdFixture) expectStatus(t *testing.T, status domain.HoldStatus, holdIDs ...ids.UUID) {
	t.Helper()
	for _, id := range holdIDs {
		got := f.store.holds[id]
		if got.Status != status || (status != domain.HoldStatusPending) != (got.SettledAt != nil) {
			t.Fatalf("hold %s is %+v, want %s", id, got, status)
		}
	}
}

func TestExpireHoldsCancelsOnlyHoldsPastTheirDeadline(t *testing.T) {
	f := newHoldFixture()
	due := f.placeExpiringHold(t, 100, time.Minute)
	atDeadline := f.placeExpiringHold(t, 50, 2*time.Minute)
	later := f.placeExpiringHold(t, 200, time.Hour)
	forever := f.placeHold(t, 300, nil)
	f.clock.Set(holdNow.Add(2 * time.Minute))

	out, err := NewExpireHolds(f.store, f.clock).Execute(context.Background(), ExpireHoldsInput{Limit: 10})
	if err != nil {
		t.Fatalf("expire: %v", err)
	}

	if len(out.Expired) != 2 || out.Expired[0].ID != due.ID || out.Expired[1].ID != atDeadline.ID {
		t.Fatalf("expired %+v, want the due hold then the one at its deadline", out.Expired)
	}
	f.expectStatus(t, domain.HoldStatusCanceled, due.ID, atDeadline.ID)
	f.expectStatus(t, domain.HoldStatusPending, later.ID, forever.ID)
	if balance := f.store.balances[f.ref(f.payer)]; balance.Posted != 1000 || balance.OnHold != 500 {
		t.Fatalf("balance after expiry: %+v, want on_hold 500", balance)
	}
	if out.Overdue != 0 || len(out.Failed) != 0 {
		t.Fatalf("overdue %s and failed %v, want none", out.Overdue, out.Failed)
	}
	last := f.store.holdEvents[len(f.store.holdEvents)-1]
	if last.ID != atDeadline.ID || last.Status != domain.HoldStatusCanceled || last.CancelReason != domain.HoldCancelExpired {
		t.Fatalf("last hold event %+v, want the cancel of the hold at its deadline", last)
	}
}

func TestExpireHoldsStopsAtTheLimitAndReportsWhatIsOverdue(t *testing.T) {
	f := newHoldFixture()
	first := f.placeExpiringHold(t, 10, time.Minute)
	f.placeExpiringHold(t, 10, 2*time.Minute)
	f.placeExpiringHold(t, 10, 3*time.Minute)
	f.clock.Set(holdNow.Add(10 * time.Minute))
	expire := NewExpireHolds(f.store, f.clock)

	out, err := expire.Execute(context.Background(), ExpireHoldsInput{Limit: 1})
	if err != nil {
		t.Fatalf("expire: %v", err)
	}
	if len(out.Expired) != 1 || out.Expired[0].ID != first.ID {
		t.Fatalf("expired %+v, want only the oldest", out.Expired)
	}
	if out.Overdue != 8*time.Minute {
		t.Fatalf("overdue %s, want 8m", out.Overdue)
	}

	out, err = expire.Execute(context.Background(), ExpireHoldsInput{Limit: 10})
	if err != nil {
		t.Fatalf("expire: %v", err)
	}
	if len(out.Expired) != 2 || out.Overdue != 0 {
		t.Fatalf("second run expired %d with overdue %s, want 2 and 0", len(out.Expired), out.Overdue)
	}
	if balance := f.store.balances[f.ref(f.payer)]; balance.OnHold != 0 {
		t.Fatalf("on_hold %d after every hold expired, want 0", balance.OnHold)
	}
}

func TestExpireHoldsSkipsAHoldThatFailsAndExpiresTheRest(t *testing.T) {
	f := newHoldFixture()
	broken := f.placeExpiringHold(t, 100, time.Minute)
	other := f.store.addAccount(500)
	expiresAt := holdNow.Add(2 * time.Minute)
	if _, err := f.create.Execute(context.Background(), CreateHoldInput{IdempotencyKey: ids.NewV7().String(), Request: domain.HoldRequest{
		LedgerID: f.store.ledgerID, AccountID: other, Asset: "BRL", BalanceKey: domain.DefaultBalanceKey, Amount: 40, ExpiresAt: &expiresAt,
	}}); err != nil {
		t.Fatalf("create hold: %v", err)
	}
	delete(f.store.accounts, f.payer)
	f.clock.Set(holdNow.Add(time.Hour))

	out, err := NewExpireHolds(f.store, f.clock).Execute(context.Background(), ExpireHoldsInput{Limit: 10})
	if err != nil {
		t.Fatalf("expire: %v", err)
	}
	if len(out.Expired) != 1 || out.Expired[0].AccountID != other {
		t.Fatalf("expired %+v, want the hold on the healthy account", out.Expired)
	}
	if _, failed := out.Failed[broken.ID]; !failed || len(out.Failed) != 1 {
		t.Fatalf("failed %v, want only %s", out.Failed, broken.ID)
	}
	if got := f.store.holds[broken.ID]; got.Status != domain.HoldStatusPending {
		t.Fatalf("failed hold is %s, want pending for the next run", got.Status)
	}
	if out.Overdue != 59*time.Minute {
		t.Fatalf("overdue %s, want 59m for the hold that failed", out.Overdue)
	}
}

func TestExpireHoldsLeavesSettledHoldsAlone(t *testing.T) {
	f := newHoldFixture()
	hold := f.placeExpiringHold(t, 300, time.Minute)
	if _, err := f.commit.Execute(context.Background(), CommitHoldInput{IdempotencyKey: ids.NewV7().String(), HoldID: hold.ID, Posting: f.buildCapture(300)}); err != nil {
		t.Fatalf("commit: %v", err)
	}
	events := len(f.store.holdEvents)
	f.clock.Set(holdNow.Add(time.Hour))

	out, err := NewExpireHolds(f.store, f.clock).Execute(context.Background(), ExpireHoldsInput{Limit: 10})
	if err != nil {
		t.Fatalf("expire: %v", err)
	}
	if len(out.Expired) != 0 || len(f.store.holdEvents) != events || f.store.holds[hold.ID].Status != domain.HoldStatusCommitted {
		t.Fatalf("expiry touched a committed hold: %+v", out)
	}
}

func TestExpireHoldsRefusesANonPositiveLimit(t *testing.T) {
	f := newHoldFixture()
	if _, err := NewExpireHolds(f.store, f.clock).Execute(context.Background(), ExpireHoldsInput{}); err == nil {
		t.Fatal("expire with limit 0 succeeded")
	}
}
