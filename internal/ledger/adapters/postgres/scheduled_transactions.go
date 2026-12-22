package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/money"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"

	"github.com/kumi-blocks/kura/internal/ledger/contract"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/kura/internal/platform/eventactor"
)

const (
	ScheduledTransactionAggregateType = "scheduled_transaction"
	ScheduledTransactionCreatedV1     = "kura.scheduled_transaction.created.v1"
	ScheduledTransactionPostedV1      = "kura.scheduled_transaction.posted.v1"
	ScheduledTransactionFailedV1      = "kura.scheduled_transaction.failed.v1"
	ScheduledTransactionCanceledV1    = "kura.scheduled_transaction.canceled.v1"
	ScheduledTransactionTopicV1       = "kura.scheduled_transaction.v1"

	scheduledTransactionsExternalID = "scheduled_transactions_external_idx"

	scheduledColumns = `id, ledger_id, status, execute_at, coalesce(external_id, ''), description, metadata, group_id, posting,
    transaction_id, coalesce(failure_code, ''), coalesce(failure_detail, ''), version, created_at, executed_at, canceled_at`

	selectScheduledForUpdate = `SELECT ` + scheduledColumns + `
FROM scheduled_transactions
WHERE id = $1
FOR UPDATE`

	selectNextDueScheduled = `SELECT ` + scheduledColumns + `
FROM scheduled_transactions
WHERE status = 'scheduled' AND execute_at <= $1 AND NOT (id = ANY($2))
ORDER BY execute_at
LIMIT 1
FOR UPDATE SKIP LOCKED`

	selectOldestDueExecution = `SELECT min(execute_at) FROM scheduled_transactions WHERE status = 'scheduled' AND execute_at <= $1`

	insertScheduled = `INSERT INTO scheduled_transactions (id, tenant_id, ledger_id, status, execute_at, external_id, description, metadata,
    group_id, posting, version, created_at)
VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''), $7, $8, $9, $10, $11, $12)`

	updateScheduled = `UPDATE scheduled_transactions
SET status = $2, transaction_id = $3, failure_code = NULLIF($4, ''), failure_detail = NULLIF($5, ''), version = $6,
    executed_at = $7, canceled_at = $8
WHERE id = $1 AND version = $9`
)

// storedPosting is the shape of scheduled_transactions.posting: the legs, or the route call, as the client sent them.
type storedPosting struct {
	Legs  []storedLeg      `json:"legs,omitempty"`
	Route *storedRouteCall `json:"route,omitempty"`
}

type storedLeg struct {
	AccountID  ids.UUID `json:"account_id"`
	Direction  string   `json:"direction"`
	Amount     int64    `json:"amount"`
	Asset      string   `json:"asset"`
	BalanceKey string   `json:"balance_key"`
}

type storedRouteCall struct {
	Code     string              `json:"code"`
	Version  int64               `json:"version,omitempty"`
	Amount   int64               `json:"amount"`
	Accounts map[string]ids.UUID `json:"accounts,omitempty"`
}

func toStoredPosting(p domain.Posting) storedPosting {
	var stored storedPosting
	if p.Route != nil {
		stored.Route = &storedRouteCall{Code: p.Route.Code, Version: p.Route.Version, Amount: p.Route.Amount, Accounts: p.Route.Accounts}
		return stored
	}
	stored.Legs = make([]storedLeg, 0, len(p.Legs))
	for _, leg := range p.Legs {
		stored.Legs = append(stored.Legs, storedLeg{
			AccountID: leg.AccountID, Direction: string(leg.Direction), Amount: leg.Amount, Asset: string(leg.Asset), BalanceKey: leg.BalanceKey,
		})
	}
	return stored
}

func (s storedPosting) toPosting() domain.Posting {
	var p domain.Posting
	if s.Route != nil {
		p.Route = &domain.RouteCall{Code: s.Route.Code, Version: s.Route.Version, Amount: s.Route.Amount, Accounts: s.Route.Accounts}
		if p.Route.Accounts == nil {
			p.Route.Accounts = map[string]ids.UUID{}
		}
		return p
	}
	p.Legs = make([]domain.Leg, 0, len(s.Legs))
	for _, leg := range s.Legs {
		p.Legs = append(p.Legs, domain.Leg{
			AccountID: leg.AccountID, Direction: domain.Direction(leg.Direction), Amount: leg.Amount, Asset: money.Asset(leg.Asset), BalanceKey: leg.BalanceKey,
		})
	}
	return p
}

func (p *postingTx) InsertScheduledTransaction(ctx context.Context, s domain.ScheduledTransaction) (err error) {
	ctx, span := startSpan(ctx, "postgres.insert_scheduled_transaction")
	defer func() { endSpan(span, err) }()

	metadata, err := json.Marshal(nonNilMetadata(s.Posting.Metadata))
	if err != nil {
		return fmt.Errorf("postgres: encode metadata: %w", err)
	}
	posting, err := json.Marshal(toStoredPosting(s.Posting))
	if err != nil {
		return fmt.Errorf("postgres: encode posting: %w", err)
	}
	_, err = p.tx.Exec(ctx, insertScheduled, s.ID, p.tenantID, s.Posting.LedgerID, string(s.Status), s.ExecuteAt, s.Posting.ExternalID,
		s.Posting.Description, metadata, toNullableID(s.Posting.GroupID), posting, s.Version, s.CreatedAt)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation && pgErr.ConstraintName == scheduledTransactionsExternalID {
		return errs.Newf(domain.ErrAlreadyExists, "external_id %s is already in use.", s.Posting.ExternalID)
	}
	if err != nil {
		return fmt.Errorf("postgres: insert scheduled transaction: %w", err)
	}
	return nil
}

func (p *postingTx) LockScheduledTransaction(ctx context.Context, id ids.UUID) (s domain.ScheduledTransaction, err error) {
	ctx, span := startSpan(ctx, "postgres.lock_scheduled_transaction")
	defer func() { endSpan(span, err) }()

	s, err = scanScheduledTransaction(p.tx.QueryRow(ctx, selectScheduledForUpdate, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ScheduledTransaction{}, errs.Newf(errs.NotFound, "Scheduled transaction %s does not exist.", id)
	}
	if err != nil {
		return domain.ScheduledTransaction{}, fmt.Errorf("postgres: lock scheduled transaction: %w", err)
	}
	return s, nil
}

func (p *postingTx) LockNextDueScheduledTransaction(ctx context.Context, now time.Time, skip []ids.UUID) (s domain.ScheduledTransaction, found bool, err error) {
	ctx, span := startSpan(ctx, "postgres.lock_next_due_scheduled_transaction")
	defer func() { endSpan(span, err) }()

	if skip == nil {
		skip = []ids.UUID{}
	}
	s, err = scanScheduledTransaction(p.tx.QueryRow(ctx, selectNextDueScheduled, now, skip))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ScheduledTransaction{}, false, nil
	}
	if err != nil {
		return domain.ScheduledTransaction{}, false, fmt.Errorf("postgres: lock next due scheduled transaction: %w", err)
	}
	return s, true, nil
}

func (p *postingTx) ReadOldestDueExecution(ctx context.Context, now time.Time) (oldest *time.Time, err error) {
	ctx, span := startSpan(ctx, "postgres.read_oldest_due_execution")
	defer func() { endSpan(span, err) }()

	if err := p.tx.QueryRow(ctx, selectOldestDueExecution, now).Scan(&oldest); err != nil {
		return nil, fmt.Errorf("postgres: read oldest due execution: %w", err)
	}
	return oldest, nil
}

func scanScheduledTransaction(row pgx.Row) (domain.ScheduledTransaction, error) {
	var (
		s                       domain.ScheduledTransaction
		status, failureCode     string
		metadata, posting       []byte
		groupID, transactionID  *ids.UUID
		stored                  storedPosting
		ledgerID                ids.UUID
		externalID, description string
	)
	err := row.Scan(&s.ID, &ledgerID, &status, &s.ExecuteAt, &externalID, &description, &metadata, &groupID, &posting,
		&transactionID, &failureCode, &s.FailureDetail, &s.Version, &s.CreatedAt, &s.ExecutedAt, &s.CanceledAt)
	if err != nil {
		return domain.ScheduledTransaction{}, err
	}
	if err := json.Unmarshal(posting, &stored); err != nil {
		return domain.ScheduledTransaction{}, fmt.Errorf("decode scheduled transaction posting: %w", err)
	}
	s.Posting = stored.toPosting()
	if err := json.Unmarshal(metadata, &s.Posting.Metadata); err != nil {
		return domain.ScheduledTransaction{}, fmt.Errorf("decode scheduled transaction metadata: %w", err)
	}
	if len(s.Posting.Metadata) == 0 {
		s.Posting.Metadata = nil
	}
	s.Posting.LedgerID, s.Posting.ExternalID, s.Posting.Description = ledgerID, externalID, description
	s.Posting.GroupID, s.TransactionID = readOptionalID(groupID), readOptionalID(transactionID)
	s.Status = domain.ScheduledTransactionStatus(status)
	s.FailureCode = errs.Code(failureCode)
	return s, nil
}

func (p *postingTx) UpdateScheduledTransaction(ctx context.Context, s domain.ScheduledTransaction) (err error) {
	ctx, span := startSpan(ctx, "postgres.update_scheduled_transaction")
	defer func() { endSpan(span, err) }()

	tag, err := p.tx.Exec(ctx, updateScheduled, s.ID, string(s.Status), toNullableID(s.TransactionID), string(s.FailureCode),
		s.FailureDetail, s.Version, s.ExecutedAt, s.CanceledAt, s.Version-1)
	if err != nil {
		return fmt.Errorf("postgres: update scheduled transaction: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("postgres: scheduled transaction %s changed while locked", s.ID)
	}
	return nil
}

func (p *postingTx) PublishScheduledTransactionEvent(ctx context.Context, s domain.ScheduledTransaction) (err error) {
	ctx, span := startSpan(ctx, "postgres.write_outbox")
	defer func() { endSpan(span, err) }()

	eventType, createdAt, err := selectScheduledEvent(s)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(contract.ToScheduledTransaction(s))
	if err != nil {
		return fmt.Errorf("postgres: encode event: %w", err)
	}
	headers, err := eventactor.BuildHeaders(ctx)
	if err != nil {
		return fmt.Errorf("postgres: build event headers: %w", err)
	}
	if err := outbox.Write(ctx, p.tx, outbox.Message{
		AggregateType:    ScheduledTransactionAggregateType,
		AggregateID:      s.ID.String(),
		AggregateVersion: s.Version,
		EventType:        eventType,
		Topic:            ScheduledTransactionTopicV1,
		Headers:          headers,
		Payload:          payload,
		CreatedAt:        createdAt,
	}); err != nil {
		return fmt.Errorf("postgres: write outbox: %w", err)
	}
	return nil
}

func selectScheduledEvent(s domain.ScheduledTransaction) (string, time.Time, error) {
	switch {
	case s.Status == domain.ScheduledTransactionScheduled:
		return ScheduledTransactionCreatedV1, s.CreatedAt, nil
	case s.Status == domain.ScheduledTransactionPosted && s.ExecutedAt != nil:
		return ScheduledTransactionPostedV1, *s.ExecutedAt, nil
	case s.Status == domain.ScheduledTransactionFailed && s.ExecutedAt != nil:
		return ScheduledTransactionFailedV1, *s.ExecutedAt, nil
	case s.Status == domain.ScheduledTransactionCanceled && s.CanceledAt != nil:
		return ScheduledTransactionCanceledV1, *s.CanceledAt, nil
	default:
		return "", time.Time{}, fmt.Errorf("postgres: scheduled transaction %s in status %q has no event", s.ID, s.Status)
	}
}
