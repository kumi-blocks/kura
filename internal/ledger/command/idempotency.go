package command

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"

	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

type storedError struct {
	Code   errs.Code `json:"code"`
	Detail string    `json:"detail,omitempty"`
}

type idempotentOutcome[T any] struct {
	Value    T
	Replayed bool
	Refusal  error
}

type idempotentApply[T any] func(ctx context.Context, tx domain.PostingTx) (value T, keptRefusal error, err error)

func runIdempotent[T any](ctx context.Context, store domain.PostingStore, key domain.IdempotencyKey, status int, apply idempotentApply[T]) (T, bool, error) {
	var outcome idempotentOutcome[T]
	err := store.RunInTx(ctx, func(ctx context.Context, tx domain.PostingTx) error {
		var txErr error
		outcome, txErr = applyOnce(ctx, tx, key, status, apply)
		return txErr
	})
	var zero T
	if err != nil {
		return zero, false, err
	}
	if outcome.Refusal != nil {
		return zero, outcome.Replayed, outcome.Refusal
	}
	return outcome.Value, outcome.Replayed, nil
}

func applyOnce[T any](ctx context.Context, tx domain.PostingTx, key domain.IdempotencyKey, status int, apply idempotentApply[T]) (idempotentOutcome[T], error) {
	stored, err := tx.ClaimIdempotencyKey(ctx, key)
	if err != nil {
		return idempotentOutcome[T]{}, err
	}
	if stored != nil {
		return replayResponse[T](key, status, *stored)
	}
	var (
		value T
		kept  error
	)
	refusal := tx.RunInSavepoint(ctx, func(ctx context.Context) error {
		var applyErr error
		value, kept, applyErr = apply(ctx, tx)
		return applyErr
	})
	if refusal == nil {
		refusal = kept
	}
	response, err := buildStoredResponse(key, status, value, refusal)
	if err != nil {
		return idempotentOutcome[T]{}, err
	}
	if err := tx.SaveIdempotencyResponse(ctx, key, response); err != nil {
		return idempotentOutcome[T]{}, err
	}
	return idempotentOutcome[T]{Value: value, Refusal: refusal}, nil
}

func buildIdempotencyKey(operation, hashVersion, key string, request any) (domain.IdempotencyKey, error) {
	if key == "" {
		return domain.IdempotencyKey{}, errs.New(errs.IdempotencyKeyRequired, "")
	}
	canonical, err := json.Marshal(request)
	if err != nil {
		return domain.IdempotencyKey{}, fmt.Errorf("encode request for hashing: %w", err)
	}
	return domain.IdempotencyKey{
		Operation:   operation,
		Key:         key,
		RequestHash: sha256.Sum256(slices.Concat([]byte(hashVersion), canonical)),
	}, nil
}

func buildStoredResponse[T any](key domain.IdempotencyKey, status int, value T, refusal error) (domain.StoredResponse, error) {
	if refusal == nil {
		body, err := json.Marshal(value)
		if err != nil {
			return domain.StoredResponse{}, fmt.Errorf("encode response for replay: %w", err)
		}
		return domain.StoredResponse{RequestHash: key.RequestHash, Status: status, Body: body}, nil
	}
	businessErr, ok := errs.As(refusal)
	if !ok || !isReplayableError(businessErr) {
		return domain.StoredResponse{}, refusal
	}
	body, err := json.Marshal(storedError{Code: businessErr.Code(), Detail: businessErr.Detail()})
	if err != nil {
		return domain.StoredResponse{}, fmt.Errorf("encode error for replay: %w", err)
	}
	return domain.StoredResponse{RequestHash: key.RequestHash, Status: businessErr.Definition().Status, Body: body}, nil
}

func isReplayableError(err *errs.Error) bool {
	status := err.Definition().Status
	return status >= 400 && status < 500 && err.Code() != errs.IdempotencyInProgress.Code && err.Code() != errs.Conflict.Code
}

func replayResponse[T any](key domain.IdempotencyKey, status int, stored domain.StoredResponse) (idempotentOutcome[T], error) {
	if stored.RequestHash != key.RequestHash {
		return idempotentOutcome[T]{}, errs.New(errs.IdempotencyKeyReused, "")
	}
	if stored.Status == status {
		var value T
		if err := json.Unmarshal(stored.Body, &value); err != nil {
			return idempotentOutcome[T]{}, fmt.Errorf("decode stored response: %w", err)
		}
		return idempotentOutcome[T]{Value: value, Replayed: true}, nil
	}
	var stErr storedError
	if err := json.Unmarshal(stored.Body, &stErr); err != nil {
		return idempotentOutcome[T]{}, fmt.Errorf("decode stored error: %w", err)
	}
	def, ok := errs.Lookup(stErr.Code)
	if !ok {
		return idempotentOutcome[T]{}, fmt.Errorf("stored error has unknown code %q", stErr.Code)
	}
	return idempotentOutcome[T]{Replayed: true, Refusal: errs.New(def, stErr.Detail)}, nil
}

func recordOutcome(span trace.Span, err error) {
	defer span.End()
	if err == nil {
		return
	}
	if e, ok := errs.As(err); ok && e.Definition().Status < http.StatusInternalServerError {
		span.AddEvent("business_error", trace.WithAttributes(attribute.String("code", string(e.Code()))))
		return
	}
	span.RecordError(err)
	span.SetStatus(codes.Error, err.Error())
}
