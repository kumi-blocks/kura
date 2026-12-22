package command

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/kumi-blocks/kura/internal/catalog/catalogapi"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

var scheduleNow = time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

func (t *fakeTx) InsertScheduledTransaction(_ context.Context, scheduled domain.ScheduledTransaction) error {
	t.store.scheduled[scheduled.ID] = scheduled
	return nil
}

func (t *fakeTx) LockScheduledTransaction(_ context.Context, id ids.UUID) (domain.ScheduledTransaction, error) {
	scheduled, ok := t.store.scheduled[id]
	if !ok {
		return domain.ScheduledTransaction{}, errs.New(errs.NotFound, "")
	}
	return scheduled, nil
}

func (t *fakeTx) LockNextDueScheduledTransaction(_ context.Context, now time.Time, skip []ids.UUID) (domain.ScheduledTransaction, bool, error) {
	var next domain.ScheduledTransaction
	found := false
	for _, scheduled := range t.store.scheduled {
		if scheduled.Status != domain.ScheduledTransactionScheduled || scheduled.ExecuteAt.After(now) || slices.Contains(skip, scheduled.ID) {
			continue
		}
		if !found || scheduled.ExecuteAt.Before(next.ExecuteAt) {
			next, found = scheduled, true
		}
	}
	return next, found, nil
}

func (t *fakeTx) ReadOldestDueExecution(_ context.Context, now time.Time) (*time.Time, error) {
	var oldest *time.Time
	for _, scheduled := range t.store.scheduled {
		if scheduled.Status == domain.ScheduledTransactionScheduled && !scheduled.ExecuteAt.After(now) && (oldest == nil || scheduled.ExecuteAt.Before(*oldest)) {
			executeAt := scheduled.ExecuteAt
			oldest = &executeAt
		}
	}
	return oldest, nil
}

func (t *fakeTx) UpdateScheduledTransaction(_ context.Context, scheduled domain.ScheduledTransaction) error {
	if scheduled.ID == t.store.brokenScheduled {
		return errors.New("connection reset")
	}
	if t.store.scheduled[scheduled.ID].Version != scheduled.Version-1 {
		return errors.New("scheduled transaction changed while locked")
	}
	t.store.scheduled[scheduled.ID] = scheduled
	return nil
}

func (t *fakeTx) PublishScheduledTransactionEvent(_ context.Context, scheduled domain.ScheduledTransaction) error {
	t.store.scheduledEvents = append(t.store.scheduledEvents, scheduled)
	return nil
}

// fakeAdmission answers with err, and with next from the call after closeAfter on.
type fakeAdmission struct {
	err        error
	next       error
	closeAfter int
	calls      int
}

func (a *fakeAdmission) AdmitPosting(context.Context) error {
	a.calls++
	if a.closeAfter > 0 && a.calls > a.closeAfter {
		return a.next
	}
	return a.err
}

var errTenantSuspended = errs.New(errs.TenantNotResolved, "tenant is suspended")

type scheduleFixture struct {
	store     *fakeStore
	clock     *clock.Fake
	admission *fakeAdmission
	create    *CreateScheduledTransaction
	cancel    *CancelScheduledTransaction
	post      *PostDueScheduledTransactions
	payer     ids.UUID
	payee     ids.UUID
}

func newScheduleFixture() scheduleFixture {
	store := newFakeStore()
	c := clock.NewFake(scheduleNow)
	admission := &fakeAdmission{}
	f := scheduleFixture{
		store:     store,
		clock:     c,
		admission: admission,
		create:    NewCreateScheduledTransaction(store, c),
		cancel:    NewCancelScheduledTransaction(store, c),
		post:      NewPostDueScheduledTransactions(store, admission, c),
	}
	f.payer, f.payee = store.addAccount(1000), store.addAccount(0)
	return f
}

func (f scheduleFixture) schedule(t *testing.T, posting domain.Posting, after time.Duration) domain.ScheduledTransaction {
	t.Helper()
	out, err := f.create.Execute(context.Background(), CreateScheduledTransactionInput{
		IdempotencyKey: ids.NewV7().String(), ExecuteAt: scheduleNow.Add(after), Posting: posting,
	})
	if err != nil {
		t.Fatalf("schedule: %v", err)
	}
	return out.ScheduledTransaction
}

func (f scheduleFixture) runDue(t *testing.T, limit int) PostDueScheduledTransactionsOutput {
	t.Helper()
	out, err := f.post.Execute(context.Background(), PostDueScheduledTransactionsInput{Limit: limit})
	if err != nil {
		t.Fatalf("post due: %v", err)
	}
	return out
}

func (f scheduleFixture) readPosted(account ids.UUID) int64 {
	return f.store.balances[domain.BalanceRef{AccountID: account, Asset: "BRL", Key: domain.DefaultBalanceKey}].Posted
}

func (f scheduleFixture) expectNothingMoved(t *testing.T) {
	t.Helper()
	if len(f.store.saved) != 0 || len(f.store.charges) != 0 || len(f.store.published) != 0 || f.readPosted(f.payer) != 1000 {
		t.Fatalf("money moved: saved %d, charges %d, payer %d", len(f.store.saved), len(f.store.charges), f.readPosted(f.payer))
	}
}

func (f scheduleFixture) expectLastEvent(t *testing.T, id ids.UUID, status domain.ScheduledTransactionStatus) {
	t.Helper()
	if last := f.store.scheduledEvents[len(f.store.scheduledEvents)-1]; last.ID != id || last.Status != status {
		t.Fatalf("last event = %+v, want %s %s", last, id, status)
	}
}

func TestCreateScheduledTransactionStoresTheRequestAsSent(t *testing.T) {
	f := newScheduleFixture()
	bank := f.store.addAccount(0)
	addPixRoute(f.store, bank, 1, "active")
	posting := buildRoutePosting(f.store, f.payer, 2000)
	posting.ExternalID = "rent-2027-01"
	in := CreateScheduledTransactionInput{IdempotencyKey: "k1", ExecuteAt: scheduleNow.Add(time.Hour), Posting: posting}

	out, err := f.create.Execute(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	scheduled := out.ScheduledTransaction
	if scheduled.Status != domain.ScheduledTransactionScheduled || scheduled.Version != 1 || !scheduled.CreatedAt.Equal(scheduleNow) {
		t.Fatalf("scheduled = %+v", scheduled)
	}
	if scheduled.Posting.Route == nil || scheduled.Posting.Route.Version != 0 || len(scheduled.Posting.Legs) != 0 || scheduled.Posting.RouteVersion != 0 {
		t.Fatalf("stored posting %+v, want the unresolved route call", scheduled.Posting)
	}
	f.expectNothingMoved(t)
	if len(f.store.scheduledEvents) != 1 || f.store.scheduledEvents[0].ID != scheduled.ID {
		t.Fatalf("events = %+v", f.store.scheduledEvents)
	}

	replay, err := f.create.Execute(context.Background(), in)
	if err != nil || !replay.Replayed || replay.ScheduledTransaction.ID != scheduled.ID || len(f.store.scheduled) != 1 {
		t.Fatalf("replay = %+v, %v", replay, err)
	}
}

func TestCreateScheduledTransactionRefusesWhatAPostingWould(t *testing.T) {
	f := newScheduleFixture()
	blocked := f.store.addAccount(0)
	f.store.accounts[blocked] = domain.PostingAccount{ID: blocked, NormalSide: domain.DirectionCredit, Status: domain.PostingAccountBlocked}
	unbalanced := buildTransfer(f.store, f.payer, f.payee, 10)
	unbalanced.Legs[1].Amount = 9
	cases := []struct {
		name    string
		after   time.Duration
		posting domain.Posting
		want    errs.Definition
	}{
		{"now", 0, buildTransfer(f.store, f.payer, f.payee, 10), errs.ValidationFailed},
		{"past", -time.Second, buildTransfer(f.store, f.payer, f.payee, 10), errs.ValidationFailed},
		{"too far", domain.MaxScheduleAhead + time.Millisecond, buildTransfer(f.store, f.payer, f.payee, 10), errs.ValidationFailed},
		{"unknown account", time.Hour, buildTransfer(f.store, f.payer, ids.NewV7(), 10), catalogapi.ErrUnknownAccount},
		{"blocked account", time.Hour, buildTransfer(f.store, f.payer, blocked, 10), catalogapi.ErrAccountBlocked},
		{"unbalanced", time.Hour, unbalanced, domain.ErrUnbalancedTransaction},
		{"unknown route", time.Hour, domain.Posting{LedgerID: f.store.ledgerID, Route: &domain.RouteCall{Code: "nope", Amount: 1}}, catalogapi.ErrUnknownRoute},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.create.Execute(context.Background(), CreateScheduledTransactionInput{
				IdempotencyKey: tc.name, ExecuteAt: scheduleNow.Add(tc.after), Posting: tc.posting,
			})
			if !errs.HasCode(err, tc.want) {
				t.Fatalf("err = %v, want %s", err, tc.want.Code)
			}
		})
	}
	if len(f.store.scheduled) != 0 || len(f.store.scheduledEvents) != 0 {
		t.Fatalf("a refused request was scheduled: %+v", f.store.scheduled)
	}
	f.schedule(t, buildTransfer(f.store, f.payer, f.payee, 5000), domain.MaxScheduleAhead)
}

func TestPostDueScheduledTransactionsPostsOnlyTheDueOnes(t *testing.T) {
	f := newScheduleFixture()
	firstPosting := buildTransfer(f.store, f.payer, f.payee, 100)
	firstPosting.ExternalID = "first"
	first := f.schedule(t, firstPosting, time.Minute)
	second := f.schedule(t, buildTransfer(f.store, f.payer, f.payee, 200), 2*time.Minute)
	later := f.schedule(t, buildTransfer(f.store, f.payer, f.payee, 300), time.Hour)
	f.clock.Set(scheduleNow.Add(2 * time.Minute))

	out := f.runDue(t, 10)

	if len(out.Posted) != 2 || out.Posted[0].ID != first.ID || out.Posted[1].ID != second.ID || len(out.Failed) != 0 || out.Overdue != 0 {
		t.Fatalf("out = %+v, want the two due ones in order", out)
	}
	if f.readPosted(f.payer) != 700 || f.readPosted(f.payee) != 300 {
		t.Fatalf("balances %d and %d, want 700 and 300", f.readPosted(f.payer), f.readPosted(f.payee))
	}
	expectPostedAs(t, f.store.scheduled[first.ID], f.store.saved[0])
	if f.store.saved[0].ExternalID != "first" {
		t.Fatalf("transaction external_id %q, want first", f.store.saved[0].ExternalID)
	}
	if f.store.scheduled[later.ID].Status != domain.ScheduledTransactionScheduled {
		t.Fatal("a scheduled transaction that is not due was posted")
	}
	f.expectLastEvent(t, second.ID, domain.ScheduledTransactionPosted)
}

func expectPostedAs(t *testing.T, posted domain.ScheduledTransaction, transaction domain.Transaction) {
	t.Helper()
	if posted.Status != domain.ScheduledTransactionPosted || posted.Version != 2 || posted.TransactionID != transaction.ID ||
		posted.ExecutedAt == nil || !posted.ExecutedAt.Equal(transaction.CreatedAt) {
		t.Fatalf("posted = %+v", posted)
	}
	if transaction.ScheduledTransactionID != posted.ID || transaction.Type != domain.TransactionTypePosting {
		t.Fatalf("transaction = %+v", transaction)
	}
}

func TestPostDueScheduledTransactionsResolvesTheRouteWhenPosting(t *testing.T) {
	f := newScheduleFixture()
	bank, newBank, revenue := f.store.addAccount(0), f.store.addAccount(0), f.store.addAccount(0)
	addPixRoute(f.store, bank, 1, "active")
	scheduled := f.schedule(t, buildRoutePosting(f.store, f.payer, 300), time.Minute)
	addPixRoute(f.store, newBank, 2, "active")
	addPixFee(f.store, f.payer, revenue, 15)
	f.clock.Set(scheduleNow.Add(time.Minute))

	out := f.runDue(t, 10)

	if len(out.Posted) != 1 || out.Posted[0].ID != scheduled.ID {
		t.Fatalf("out = %+v", out)
	}
	transaction := f.store.saved[0]
	if transaction.RouteVersion != 2 || transaction.Entries[1].AccountID != newBank || len(transaction.Entries) != 4 {
		t.Fatalf("transaction = %+v, want route version 2 with its fee", transaction)
	}
	if len(f.store.charges) != 1 || f.readPosted(f.payer) != 685 {
		t.Fatalf("charges %+v, payer %d", f.store.charges, f.readPosted(f.payer))
	}
}

func TestPostDueScheduledTransactionsFailsOnABusinessRuleWithoutMovingMoney(t *testing.T) {
	f := newScheduleFixture()
	scheduled := f.schedule(t, buildTransfer(f.store, f.payer, f.payee, 5000), time.Minute)
	f.clock.Set(scheduleNow.Add(time.Hour))

	out := f.runDue(t, 10)

	if len(out.Failed) != 1 || len(out.Posted) != 0 || len(out.Skipped) != 0 || out.Overdue != 0 {
		t.Fatalf("out = %+v, want one failed", out)
	}
	expectFailedWith(t, f.store.scheduled[scheduled.ID], domain.ErrInsufficientFunds)
	f.expectNothingMoved(t)
	f.expectLastEvent(t, scheduled.ID, domain.ScheduledTransactionFailed)
	if again := f.runDue(t, 10); len(again.Posted)+len(again.Failed) != 0 {
		t.Fatalf("a failed scheduled transaction ran again: %+v", again)
	}
}

func expectFailedWith(t *testing.T, failed domain.ScheduledTransaction, code errs.Definition) {
	t.Helper()
	if failed.Status != domain.ScheduledTransactionFailed || failed.FailureCode != code.Code || failed.FailureDetail == "" {
		t.Fatalf("failed = %+v, want %s", failed, code.Code)
	}
	if failed.Version != 2 || failed.ExecutedAt == nil || !failed.TransactionID.IsNil() {
		t.Fatalf("failed = %+v", failed)
	}
}

func TestPostDueScheduledTransactionsSkipsAnInfrastructureErrorAndPostsTheRest(t *testing.T) {
	f := newScheduleFixture()
	broken := f.schedule(t, buildTransfer(f.store, f.payer, f.payee, 100), time.Minute)
	healthy := f.schedule(t, buildTransfer(f.store, f.payer, f.payee, 200), 2*time.Minute)
	f.store.brokenScheduled = broken.ID
	f.clock.Set(scheduleNow.Add(time.Hour))

	out := f.runDue(t, 10)

	if len(out.Posted) != 1 || out.Posted[0].ID != healthy.ID {
		t.Fatalf("posted %+v, want the healthy one", out.Posted)
	}
	if _, skipped := out.Skipped[broken.ID]; !skipped || len(out.Skipped) != 1 {
		t.Fatalf("skipped %v, want only %s", out.Skipped, broken.ID)
	}
	if got := f.store.scheduled[broken.ID]; got.Status != domain.ScheduledTransactionScheduled || got.Version != 1 {
		t.Fatalf("broken = %+v, want still scheduled", got)
	}
	if f.readPosted(f.payer) != 800 || len(f.store.saved) != 1 {
		t.Fatalf("payer %d with %d transactions, want only the healthy posting", f.readPosted(f.payer), len(f.store.saved))
	}
	if out.Overdue != 59*time.Minute {
		t.Fatalf("overdue %s, want 59m for the one left", out.Overdue)
	}
}

func TestPostDueScheduledTransactionsStopsAtTheLimit(t *testing.T) {
	f := newScheduleFixture()
	first := f.schedule(t, buildTransfer(f.store, f.payer, f.payee, 1), time.Minute)
	f.schedule(t, buildTransfer(f.store, f.payer, f.payee, 1), 2*time.Minute)
	f.clock.Set(scheduleNow.Add(5 * time.Minute))

	out := f.runDue(t, 1)

	if len(out.Posted) != 1 || out.Posted[0].ID != first.ID || out.Overdue != 3*time.Minute {
		t.Fatalf("out = %+v, want the oldest posted and 3m overdue", out)
	}
	if _, err := f.post.Execute(context.Background(), PostDueScheduledTransactionsInput{}); err == nil {
		t.Fatal("limit 0 accepted")
	}
}

func TestCancelScheduledTransaction(t *testing.T) {
	f := newScheduleFixture()
	scheduled := f.schedule(t, buildTransfer(f.store, f.payer, f.payee, 100), time.Hour)
	f.clock.Set(scheduleNow.Add(time.Minute))

	out, err := f.cancel.Execute(context.Background(), CancelScheduledTransactionInput{ScheduledTransactionID: scheduled.ID})
	if err != nil {
		t.Fatal(err)
	}
	canceled := out.ScheduledTransaction
	if canceled.Status != domain.ScheduledTransactionCanceled || canceled.Version != 2 || canceled.CanceledAt == nil ||
		!canceled.CanceledAt.Equal(scheduleNow.Add(time.Minute)) || f.store.scheduled[scheduled.ID].Status != domain.ScheduledTransactionCanceled {
		t.Fatalf("canceled = %+v", canceled)
	}
	if last := f.store.scheduledEvents[len(f.store.scheduledEvents)-1]; last.Status != domain.ScheduledTransactionCanceled {
		t.Fatalf("last event = %+v", last)
	}
	f.clock.Set(scheduleNow.Add(2 * time.Hour))
	if posted := f.runDue(t, 10); len(posted.Posted) != 0 || len(f.store.saved) != 0 {
		t.Fatalf("a canceled scheduled transaction was posted: %+v", posted)
	}

	_, err = f.cancel.Execute(context.Background(), CancelScheduledTransactionInput{ScheduledTransactionID: scheduled.ID})
	if !errs.HasCode(err, domain.ErrScheduledTransactionNotPending) {
		t.Fatalf("second cancel: %v, want KURA-0024", err)
	}
	_, err = f.cancel.Execute(context.Background(), CancelScheduledTransactionInput{ScheduledTransactionID: ids.NewV7()})
	if !errs.HasCode(err, errs.NotFound) {
		t.Fatalf("unknown: %v, want KUMI-0005", err)
	}
}

func TestCancelScheduledTransactionRefusesAPostedOne(t *testing.T) {
	f := newScheduleFixture()
	scheduled := f.schedule(t, buildTransfer(f.store, f.payer, f.payee, 100), time.Minute)
	f.clock.Set(scheduleNow.Add(time.Minute))
	f.runDue(t, 10)
	events := len(f.store.scheduledEvents)

	_, err := f.cancel.Execute(context.Background(), CancelScheduledTransactionInput{ScheduledTransactionID: scheduled.ID})
	if !errs.HasCode(err, domain.ErrScheduledTransactionNotPending) {
		t.Fatalf("err = %v, want KURA-0024", err)
	}
	if e, _ := errs.As(err); e.Detail() != "Scheduled transaction "+scheduled.ID.String()+" is posted." {
		t.Fatalf("detail = %q", e.Detail())
	}
	if f.store.scheduled[scheduled.ID].Status != domain.ScheduledTransactionPosted || len(f.store.scheduledEvents) != events {
		t.Fatal("a refused cancel changed the scheduled transaction")
	}
}

func TestPostDueScheduledTransactionsOfARefusedTenantFailAndNeverRunAfterItsReturn(t *testing.T) {
	refusals := map[string]*errs.Error{
		"suspended":      errTenantSuspended,
		"closed":         errs.New(errs.TenantNotResolved, "tenant is closed"),
		"not contracted": errs.New(errs.ModuleNotContracted, "product kura is not contracted"),
		"usage blocked":  errs.New(errs.UsageLimitReached, "usage limit reached on kura"),
	}
	for name, refusal := range refusals {
		t.Run(name, func(t *testing.T) {
			f := newScheduleFixture()
			missed := f.schedule(t, buildTransfer(f.store, f.payer, f.payee, 100), time.Minute)
			later := f.schedule(t, buildTransfer(f.store, f.payer, f.payee, 200), time.Hour)
			f.admission.err = refusal
			f.clock.Set(scheduleNow.Add(2 * time.Minute))

			out := f.runDue(t, 10)

			if len(out.Failed) != 1 || len(out.Posted) != 0 || len(out.Skipped) != 0 || out.Overdue != 0 {
				t.Fatalf("out = %+v, want only the due one failed", out)
			}
			failed := f.store.scheduled[missed.ID]
			expectFailedWith(t, failed, refusal.Definition())
			if failed.FailureDetail != refusal.Detail() {
				t.Fatalf("detail %q, want %q", failed.FailureDetail, refusal.Detail())
			}
			f.expectNothingMoved(t)
			f.expectLastEvent(t, missed.ID, domain.ScheduledTransactionFailed)

			f.admission.err = nil
			f.clock.Set(scheduleNow.Add(time.Hour))
			back := f.runDue(t, 10)

			if len(back.Posted) != 1 || back.Posted[0].ID != later.ID || len(back.Failed) != 0 {
				t.Fatalf("after the return = %+v, want only the one that became due then", back)
			}
			if f.readPosted(f.payer) != 800 || len(f.store.saved) != 1 {
				t.Fatalf("payer %d with %d transactions, want 800 and one", f.readPosted(f.payer), len(f.store.saved))
			}
		})
	}
}

func TestPostDueScheduledTransactionsWaitsWhileTheAdmissionIsUnknown(t *testing.T) {
	f := newScheduleFixture()
	scheduled := f.schedule(t, buildTransfer(f.store, f.payer, f.payee, 100), time.Minute)
	f.clock.Set(scheduleNow.Add(time.Minute))
	unknown := errors.New("registry not loaded")
	f.admission.err = unknown
	events := len(f.store.scheduledEvents)

	out, err := f.post.Execute(context.Background(), PostDueScheduledTransactionsInput{Limit: 10})

	if !errors.Is(err, unknown) || len(out.Posted)+len(out.Failed)+len(out.Skipped) != 0 {
		t.Fatalf("out = %+v, %v, want the round to stop", out, err)
	}
	if got := f.store.scheduled[scheduled.ID]; got.Status != domain.ScheduledTransactionScheduled || got.Version != 1 || len(f.store.scheduledEvents) != events {
		t.Fatalf("scheduled = %+v, want it untouched", got)
	}
	f.expectNothingMoved(t)

	f.admission.err = nil
	if back := f.runDue(t, 10); len(back.Posted) != 1 || back.Posted[0].ID != scheduled.ID || len(f.store.saved) != 1 {
		t.Fatalf("out = %+v, want it posted once the admission is known", back)
	}
}

func TestSuspensionDuringARoundStopsTheNextPostingAndKeepsTheOneUnderWay(t *testing.T) {
	f := newScheduleFixture()
	underWay := f.schedule(t, buildTransfer(f.store, f.payer, f.payee, 100), time.Minute)
	next := f.schedule(t, buildTransfer(f.store, f.payer, f.payee, 200), 2*time.Minute)
	f.clock.Set(scheduleNow.Add(time.Hour))
	f.admission.closeAfter, f.admission.next = 2, errTenantSuspended

	out := f.runDue(t, 10)

	if len(out.Posted) != 1 || out.Posted[0].ID != underWay.ID || len(out.Failed) != 1 || out.Failed[0].ID != next.ID {
		t.Fatalf("out = %+v, want the admitted one posted and the next one failed", out)
	}
	expectPostedAs(t, f.store.scheduled[underWay.ID], f.store.saved[0])
	expectFailedWith(t, f.store.scheduled[next.ID], errs.TenantNotResolved)
	if f.readPosted(f.payer) != 900 || len(f.store.saved) != 1 {
		t.Fatalf("payer %d with %d transactions, want only the admitted posting", f.readPosted(f.payer), len(f.store.saved))
	}
}

func TestAdmissionLostDuringARoundLeavesTheRestScheduled(t *testing.T) {
	f := newScheduleFixture()
	f.schedule(t, buildTransfer(f.store, f.payer, f.payee, 100), time.Minute)
	next := f.schedule(t, buildTransfer(f.store, f.payer, f.payee, 200), 2*time.Minute)
	f.clock.Set(scheduleNow.Add(time.Hour))
	f.admission.closeAfter, f.admission.next = 2, errors.New("tenant is not in the registry")

	out := f.runDue(t, 10)

	if _, skipped := out.Skipped[next.ID]; !skipped || len(out.Posted) != 1 || len(out.Failed) != 0 {
		t.Fatalf("out = %+v, want the second one skipped", out)
	}
	if got := f.store.scheduled[next.ID]; got.Status != domain.ScheduledTransactionScheduled || got.Version != 1 {
		t.Fatalf("next = %+v, want still scheduled", got)
	}
}
