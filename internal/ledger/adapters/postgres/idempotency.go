package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
)

const (
	tryLockIdempotencyKey = `SELECT pg_try_advisory_xact_lock(hashtextextended($1 || ' ' || $2 || ' ' || $3, 0))`

	selectIdempotencyKey = `SELECT request_hash, response_status, response_body
FROM idempotency_keys
WHERE tenant_id = $1 AND operation = $2 AND key = $3 AND expires_at > now() AND response_status IS NOT NULL`

	upsertIdempotencyKey = `INSERT INTO idempotency_keys
    (tenant_id, operation, key, request_hash, response_status, response_body, created_at, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, now(), now() + make_interval(secs => $7))
ON CONFLICT (tenant_id, operation, key) DO UPDATE
SET request_hash = EXCLUDED.request_hash,
    response_status = EXCLUDED.response_status,
    response_body = EXCLUDED.response_body,
    created_at = EXCLUDED.created_at,
    expires_at = EXCLUDED.expires_at`
)

func (p *postingTx) ClaimIdempotencyKey(ctx context.Context, key domain.IdempotencyKey) (stored *domain.StoredResponse, err error) {
	ctx, span := startSpan(ctx, "postgres.claim_idempotency_key")
	defer func() { endSpan(span, err) }()

	var locked bool
	if err = p.tx.QueryRow(ctx, tryLockIdempotencyKey, p.tenantID.String(), key.Operation, key.Key).Scan(&locked); err != nil {
		return nil, fmt.Errorf("postgres: lock idempotency key: %w", err)
	}
	if !locked {
		return nil, errs.New(errs.IdempotencyInProgress, "")
	}
	var (
		hash   []byte
		status int
		body   []byte
	)
	err = p.tx.QueryRow(ctx, selectIdempotencyKey, p.tenantID, key.Operation, key.Key).Scan(&hash, &status, &body)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("postgres: read idempotency key: %w", err)
	}
	response := domain.StoredResponse{Status: status, Body: body}
	if copy(response.RequestHash[:], hash) != len(response.RequestHash) {
		return nil, fmt.Errorf("postgres: idempotency key has a %d-byte hash", len(hash))
	}
	return &response, nil
}

func (p *postingTx) SaveIdempotencyResponse(ctx context.Context, key domain.IdempotencyKey, response domain.StoredResponse) (err error) {
	ctx, span := startSpan(ctx, "postgres.save_idempotency_response")
	defer func() { endSpan(span, err) }()

	if _, err := p.tx.Exec(ctx, upsertIdempotencyKey, p.tenantID, key.Operation, key.Key, response.RequestHash[:],
		response.Status, response.Body, p.retention.Seconds()); err != nil {
		return fmt.Errorf("postgres: save idempotency key: %w", err)
	}
	return nil
}
