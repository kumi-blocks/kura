package domain

import (
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

func TestCheckExecuteAt(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name      string
		executeAt time.Time
		want      errs.Definition
	}{
		{"past", now.Add(-time.Second), errs.ValidationFailed},
		{"now", now, errs.ValidationFailed},
		{"just after", now.Add(time.Millisecond), errs.Definition{}},
		{"366 days ahead", now.Add(MaxScheduleAhead), errs.Definition{}},
		{"past 366 days", now.Add(MaxScheduleAhead + time.Millisecond), errs.ValidationFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckExecuteAt(tt.executeAt, now)
			assertCode(t, err, tt.want)
			if e, ok := errs.As(err); ok && (len(e.Fields()) != 1 || e.Fields()[0].Field != "execute_at") {
				t.Fatalf("fields %+v, want execute_at", e.Fields())
			}
		})
	}
}

var transitionAt = time.Date(2027, 1, 5, 12, 0, 1, 0, time.UTC)

func buildScheduled() ScheduledTransaction {
	return ScheduledTransaction{ID: ids.NewV7(), Status: ScheduledTransactionScheduled, Version: 1}
}

func TestScheduledTransactionIsMarkedPosted(t *testing.T) {
	scheduled := buildScheduled()
	assertCode(t, scheduled.CheckScheduled(), errs.Definition{})
	transactionID := ids.NewV7()
	posted := scheduled.MarkPosted(transactionID, transitionAt)
	if posted.Status != ScheduledTransactionPosted || posted.TransactionID != transactionID || posted.Version != 2 || !posted.ExecutedAt.Equal(transitionAt) {
		t.Fatalf("posted = %+v", posted)
	}
	if scheduled.Status != ScheduledTransactionScheduled || scheduled.Version != 1 {
		t.Fatalf("a transition changed the original: %+v", scheduled)
	}
}

func TestScheduledTransactionIsMarkedFailed(t *testing.T) {
	failed := buildScheduled().MarkFailed(errs.New(ErrInsufficientFunds, "not enough"), transitionAt)
	if failed.Status != ScheduledTransactionFailed || failed.FailureCode != ErrInsufficientFunds.Code || failed.FailureDetail != "not enough" {
		t.Fatalf("failed = %+v", failed)
	}
	if failed.Version != 2 || !failed.ExecutedAt.Equal(transitionAt) || !failed.TransactionID.IsNil() {
		t.Fatalf("failed = %+v", failed)
	}
}

func TestScheduledTransactionIsCanceled(t *testing.T) {
	canceled := buildScheduled().Cancel(transitionAt)
	if canceled.Status != ScheduledTransactionCanceled || canceled.Version != 2 || !canceled.CanceledAt.Equal(transitionAt) || canceled.ExecutedAt != nil {
		t.Fatalf("canceled = %+v", canceled)
	}
}

func TestCheckScheduledRefusesAFinalStatus(t *testing.T) {
	scheduled := buildScheduled()
	finals := []ScheduledTransaction{
		scheduled.MarkPosted(ids.NewV7(), transitionAt),
		scheduled.MarkFailed(errs.New(ErrInsufficientFunds, "not enough"), transitionAt),
		scheduled.Cancel(transitionAt),
	}
	for _, final := range finals {
		err := final.CheckScheduled()
		assertCode(t, err, ErrScheduledTransactionNotPending)
		if e, _ := errs.As(err); e.Detail() != "Scheduled transaction "+final.ID.String()+" is "+string(final.Status)+"." {
			t.Fatalf("detail %q", e.Detail())
		}
	}
}
