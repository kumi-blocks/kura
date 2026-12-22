// Package postgres keeps the answers of the Idempotency-Key in idempotency_keys, a table of the ledger schema that the
// writes of every module reach in their own transaction.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/kumi-blocks/kura/internal/idempotency"
)

const (
	instrumentationName = "github.com/kumi-blocks/kura/internal/idempotency/postgres"

	DefaultRetention = 7 * 24 * time.Hour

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

var _ idempotency.Keeper = Keeper{}

type Keeper struct {
	tx        pgx.Tx
	tenantID  ids.UUID
	retention time.Duration
}

func NewKeeper(tx pgx.Tx, tenantID ids.UUID, retention time.Duration) Keeper {
	return Keeper{tx: tx, tenantID: tenantID, retention: retention}
}

func (k Keeper) ClaimIdempotencyKey(ctx context.Context, key idempotency.Key) (stored *idempotency.StoredResponse, err error) {
	ctx, span := startSpan(ctx, "postgres.claim_idempotency_key")
	defer func() { endSpan(span, err) }()

	var locked bool
	if err = k.tx.QueryRow(ctx, tryLockIdempotencyKey, k.tenantID.String(), key.Operation, key.Key).Scan(&locked); err != nil {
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
	err = k.tx.QueryRow(ctx, selectIdempotencyKey, k.tenantID, key.Operation, key.Key).Scan(&hash, &status, &body)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("postgres: read idempotency key: %w", err)
	}
	response := idempotency.StoredResponse{Status: status, Body: body}
	if copy(response.RequestHash[:], hash) != len(response.RequestHash) {
		return nil, fmt.Errorf("postgres: idempotency key has a %d-byte hash", len(hash))
	}
	return &response, nil
}

func (k Keeper) SaveIdempotencyResponse(ctx context.Context, key idempotency.Key, response idempotency.StoredResponse) (err error) {
	ctx, span := startSpan(ctx, "postgres.save_idempotency_response")
	defer func() { endSpan(span, err) }()

	if _, err := k.tx.Exec(ctx, upsertIdempotencyKey, k.tenantID, key.Operation, key.Key, response.RequestHash[:],
		response.Status, response.Body, k.retention.Seconds()); err != nil {
		return fmt.Errorf("postgres: save idempotency key: %w", err)
	}
	return nil
}

func (k Keeper) RunInSavepoint(ctx context.Context, fn func(ctx context.Context) error) error {
	savepoint, err := k.tx.Begin(ctx)
	if err != nil {
		return fmt.Errorf("postgres: savepoint: %w", err)
	}
	if err := fn(ctx); err != nil {
		if rbErr := savepoint.Rollback(ctx); rbErr != nil {
			return errors.Join(err, fmt.Errorf("postgres: rollback to savepoint: %w", rbErr))
		}
		return err
	}
	if err := savepoint.Commit(ctx); err != nil {
		return fmt.Errorf("postgres: release savepoint: %w", err)
	}
	return nil
}

func startSpan(ctx context.Context, name string) (context.Context, trace.Span) {
	return otel.Tracer(instrumentationName).Start(ctx, name)
}

func endSpan(span trace.Span, err error) {
	defer span.End()
	if err == nil {
		return
	}
	if e, ok := errs.As(err); ok && e.Definition().Status < 500 {
		return
	}
	span.RecordError(err)
	span.SetStatus(codes.Error, err.Error())
}
