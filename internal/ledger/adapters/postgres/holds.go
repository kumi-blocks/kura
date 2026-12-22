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
	HoldAggregateType = "hold"
	HoldCreatedV1     = "kura.hold.created.v1"
	HoldCommittedV1   = "kura.hold.committed.v1"
	HoldCanceledV1    = "kura.hold.canceled.v1"
	HoldExpiredV1     = "kura.hold.expired.v1"
	HoldTopicV1       = "kura.hold.v1"

	uniqueViolation = "23505"
	holdsExternalID = "holds_external_idx"

	holdColumns = `id, ledger_id, account_id, asset_code, balance_key, amount, committed_amount, status,
    coalesce(external_id, ''), description, metadata, transaction_id, version, balance_version, expires_at, created_at, settled_at,
    coalesce(cancel_reason, '')`

	selectHoldForUpdate = `SELECT ` + holdColumns + `
FROM holds
WHERE id = $1
FOR UPDATE`

	selectNextExpiredHold = `SELECT ` + holdColumns + `
FROM holds
WHERE status = 'pending' AND expires_at <= $1 AND NOT (id = ANY($2))
ORDER BY expires_at
LIMIT 1
FOR UPDATE SKIP LOCKED`

	selectOldestExpiry = `SELECT min(expires_at) FROM holds WHERE status = 'pending' AND expires_at <= $1`

	insertHold = `INSERT INTO holds (id, tenant_id, ledger_id, account_id, asset_code, balance_key, amount, status,
    external_id, description, metadata, version, balance_version, expires_at, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NULLIF($9, ''), $10, $11, $12, $13, $14, $15)`

	updateHold = `UPDATE holds
SET status = $2, committed_amount = $3, transaction_id = $4, version = $5, balance_version = $6, settled_at = $7,
    cancel_reason = NULLIF($9, '')
WHERE id = $1 AND version = $8`
)

func (p *postingTx) LockHold(ctx context.Context, holdID ids.UUID) (hold domain.Hold, err error) {
	ctx, span := startSpan(ctx, "postgres.lock_hold")
	defer func() { endSpan(span, err) }()

	hold, err = scanHold(p.tx.QueryRow(ctx, selectHoldForUpdate, holdID))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Hold{}, errs.Newf(errs.NotFound, "Hold %s does not exist.", holdID)
	}
	if err != nil {
		return domain.Hold{}, fmt.Errorf("postgres: lock hold: %w", err)
	}
	return hold, nil
}

func (p *postingTx) LockNextExpiredHold(ctx context.Context, now time.Time, skip []ids.UUID) (hold domain.Hold, found bool, err error) {
	ctx, span := startSpan(ctx, "postgres.lock_next_expired_hold")
	defer func() { endSpan(span, err) }()

	if skip == nil {
		skip = []ids.UUID{}
	}
	hold, err = scanHold(p.tx.QueryRow(ctx, selectNextExpiredHold, now, skip))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Hold{}, false, nil
	}
	if err != nil {
		return domain.Hold{}, false, fmt.Errorf("postgres: lock next expired hold: %w", err)
	}
	return hold, true, nil
}

func (p *postingTx) ReadOldestExpiry(ctx context.Context, now time.Time) (oldest *time.Time, err error) {
	ctx, span := startSpan(ctx, "postgres.read_oldest_expiry")
	defer func() { endSpan(span, err) }()

	if err := p.tx.QueryRow(ctx, selectOldestExpiry, now).Scan(&oldest); err != nil {
		return nil, fmt.Errorf("postgres: read oldest expiry: %w", err)
	}
	return oldest, nil
}

func scanHold(row pgx.Row) (domain.Hold, error) {
	var (
		hold          domain.Hold
		asset, status string
		cancelReason  string
		metadata      []byte
		transactionID *ids.UUID
	)
	err := row.Scan(&hold.ID, &hold.LedgerID, &hold.AccountID, &asset, &hold.BalanceKey,
		&hold.Amount, &hold.CommittedAmount, &status, &hold.ExternalID, &hold.Description, &metadata, &transactionID,
		&hold.Version, &hold.BalanceVersion, &hold.ExpiresAt, &hold.CreatedAt, &hold.SettledAt, &cancelReason)
	if err != nil {
		return domain.Hold{}, err
	}
	if err := json.Unmarshal(metadata, &hold.Metadata); err != nil {
		return domain.Hold{}, fmt.Errorf("decode hold metadata: %w", err)
	}
	if len(hold.Metadata) == 0 {
		hold.Metadata = nil
	}
	if transactionID != nil {
		hold.TransactionID = *transactionID
	}
	hold.Asset = money.Asset(asset)
	hold.Status = domain.HoldStatus(status)
	hold.CancelReason = domain.HoldCancelReason(cancelReason)
	return hold, nil
}

func (p *postingTx) InsertHold(ctx context.Context, h domain.Hold) (err error) {
	ctx, span := startSpan(ctx, "postgres.insert_hold")
	defer func() { endSpan(span, err) }()

	metadata, err := json.Marshal(nonNilMetadata(h.Metadata))
	if err != nil {
		return fmt.Errorf("postgres: encode metadata: %w", err)
	}
	_, err = p.tx.Exec(ctx, insertHold, h.ID, p.tenantID, h.LedgerID, h.AccountID, string(h.Asset), h.BalanceKey, h.Amount,
		string(h.Status), h.ExternalID, h.Description, metadata, h.Version, h.BalanceVersion, h.ExpiresAt, h.CreatedAt)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation && pgErr.ConstraintName == holdsExternalID {
		return errs.Newf(domain.ErrAlreadyExists, "external_id %s is already in use.", h.ExternalID)
	}
	if err != nil {
		return fmt.Errorf("postgres: insert hold: %w", err)
	}
	return nil
}

func (p *postingTx) UpdateHold(ctx context.Context, h domain.Hold) (err error) {
	ctx, span := startSpan(ctx, "postgres.update_hold")
	defer func() { endSpan(span, err) }()

	tag, err := p.tx.Exec(ctx, updateHold, h.ID, string(h.Status), h.CommittedAmount, toNullableID(h.TransactionID),
		h.Version, h.BalanceVersion, h.SettledAt, h.Version-1, string(h.CancelReason))
	if err != nil {
		return fmt.Errorf("postgres: update hold: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("postgres: hold %s changed while locked", h.ID)
	}
	return nil
}

func (p *postingTx) PublishHoldEvent(ctx context.Context, h domain.Hold) (err error) {
	ctx, span := startSpan(ctx, "postgres.write_outbox")
	defer func() { endSpan(span, err) }()

	eventType, err := selectHoldEventType(h)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(contract.ToHold(h))
	if err != nil {
		return fmt.Errorf("postgres: encode event: %w", err)
	}
	createdAt := h.CreatedAt
	if h.SettledAt != nil {
		createdAt = *h.SettledAt
	}
	headers, err := eventactor.BuildHeaders(ctx)
	if err != nil {
		return fmt.Errorf("postgres: build event headers: %w", err)
	}
	if err := outbox.Write(ctx, p.tx, outbox.Message{
		AggregateType:    HoldAggregateType,
		AggregateID:      h.ID.String(),
		AggregateVersion: h.Version,
		EventType:        eventType,
		Topic:            HoldTopicV1,
		Headers:          headers,
		Payload:          payload,
		CreatedAt:        createdAt,
	}); err != nil {
		return fmt.Errorf("postgres: write outbox: %w", err)
	}
	return nil
}

func selectHoldEventType(h domain.Hold) (string, error) {
	switch h.Status {
	case domain.HoldStatusPending:
		return HoldCreatedV1, nil
	case domain.HoldStatusCommitted:
		return HoldCommittedV1, nil
	case domain.HoldStatusCanceled:
		if h.CancelReason == domain.HoldCancelExpired {
			return HoldExpiredV1, nil
		}
		return HoldCanceledV1, nil
	default:
		return "", fmt.Errorf("postgres: hold status %q has no event", h.Status)
	}
}
