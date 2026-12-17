package domain

import (
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

const MaxScheduleAhead = 366 * 24 * time.Hour

type ScheduledTransactionStatus string

const (
	ScheduledTransactionScheduled ScheduledTransactionStatus = "scheduled"
	ScheduledTransactionPosted    ScheduledTransactionStatus = "posted"
	ScheduledTransactionFailed    ScheduledTransactionStatus = "failed"
	ScheduledTransactionCanceled  ScheduledTransactionStatus = "canceled"
)

// ScheduledTransaction is a posting the scheduler runs once at ExecuteAt. Posting is the request as the client
// sent it, so the route version, when not pinned, and the fees are resolved when it is posted.
type ScheduledTransaction struct {
	ID            ids.UUID
	Status        ScheduledTransactionStatus
	ExecuteAt     time.Time
	Posting       Posting
	TransactionID ids.UUID
	FailureCode   errs.Code
	FailureDetail string
	Version       int64
	CreatedAt     time.Time
	ExecutedAt    *time.Time
	CanceledAt    *time.Time
}

func CheckExecuteAt(executeAt, now time.Time) error {
	if !executeAt.After(now) || executeAt.After(now.Add(MaxScheduleAhead)) {
		return errs.New(errs.ValidationFailed, "execute_at must be in the future and at most 366 days ahead").
			WithFields(errs.FieldError{Field: "execute_at", Code: errs.InvalidField.Code})
	}
	return nil
}

func (s ScheduledTransaction) CheckScheduled() error {
	if s.Status != ScheduledTransactionScheduled {
		return errs.Newf(ErrScheduledTransactionNotPending, "Scheduled transaction %s is %s.", s.ID, s.Status)
	}
	return nil
}

func (s ScheduledTransaction) MarkPosted(transactionID ids.UUID, now time.Time) ScheduledTransaction {
	s.Status = ScheduledTransactionPosted
	s.TransactionID = transactionID
	s.ExecutedAt = &now
	s.Version++
	return s
}

func (s ScheduledTransaction) MarkFailed(refusal *errs.Error, now time.Time) ScheduledTransaction {
	s.Status = ScheduledTransactionFailed
	s.FailureCode = refusal.Code()
	s.FailureDetail = refusal.Detail()
	s.ExecutedAt = &now
	s.Version++
	return s
}

func (s ScheduledTransaction) Cancel(now time.Time) ScheduledTransaction {
	s.Status = ScheduledTransactionCanceled
	s.CanceledAt = &now
	s.Version++
	return s
}
