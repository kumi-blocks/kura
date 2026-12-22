// Package idempotency runs a write once per Idempotency-Key: the answer is kept in the same transaction as the write,
// and the same request with the same key gets it again.
package idempotency

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
)

type Key struct {
	Operation   string
	Key         string
	RequestHash [32]byte
}

type StoredResponse struct {
	RequestHash [32]byte
	Status      int
	Body        []byte
}

// Keeper keeps the answers inside one transaction. ClaimIdempotencyKey refuses a key another transaction holds, with
// KUMI-0009.
type Keeper interface {
	ClaimIdempotencyKey(ctx context.Context, key Key) (*StoredResponse, error)
	SaveIdempotencyResponse(ctx context.Context, key Key, response StoredResponse) error
	RunInSavepoint(ctx context.Context, fn func(ctx context.Context) error) error
}

// Store opens the transaction that a write and its answer share.
type Store interface {
	RunWithKeeper(ctx context.Context, fn func(ctx context.Context, keeper Keeper) error) error
}

type Outcome[T any] struct {
	Value    T
	Replayed bool
	Refusal  error
}

// Unwrap returns the refusal, when there is one, as the error.
func (o Outcome[T]) Unwrap() (T, bool, error) {
	if o.Refusal != nil {
		var zero T
		return zero, o.Replayed, o.Refusal
	}
	return o.Value, o.Replayed, nil
}

// Apply is the write. A keptRefusal is answered as an error without undoing what the write did.
type Apply[T any] func(ctx context.Context) (value T, keptRefusal error, err error)

type storedError struct {
	Code   errs.Code `json:"code"`
	Detail string    `json:"detail,omitempty"`
}

// BuildKey needs a request whose JSON tells two different requests apart.
func BuildKey(operation, hashVersion, key string, request any) (Key, error) {
	if key == "" {
		return Key{}, errs.New(errs.IdempotencyKeyRequired, "")
	}
	canonical, err := json.Marshal(request)
	if err != nil {
		return Key{}, fmt.Errorf("encode request for hashing: %w", err)
	}
	return Key{
		Operation:   operation,
		Key:         key,
		RequestHash: sha256.Sum256(slices.Concat([]byte(hashVersion), canonical)),
	}, nil
}

// RunOnce runs apply in a transaction of its own, or answers what the key already has.
func RunOnce[T any](ctx context.Context, store Store, key Key, status int, apply func(ctx context.Context) (T, error)) (T, bool, error) {
	var outcome Outcome[T]
	err := store.RunWithKeeper(ctx, func(ctx context.Context, keeper Keeper) error {
		var applyErr error
		outcome, applyErr = ApplyOnce(ctx, keeper, key, status, func(ctx context.Context) (T, error, error) {
			value, writeErr := apply(ctx)
			return value, nil, writeErr
		})
		return applyErr
	})
	if err != nil {
		var zero T
		return zero, false, err
	}
	return outcome.Unwrap()
}

// ApplyOnce runs apply inside the transaction of keeper, or answers what the key already has.
func ApplyOnce[T any](ctx context.Context, keeper Keeper, key Key, status int, apply Apply[T]) (Outcome[T], error) {
	stored, err := keeper.ClaimIdempotencyKey(ctx, key)
	if err != nil {
		return Outcome[T]{}, err
	}
	if stored != nil {
		return replayResponse[T](key, status, *stored)
	}
	var (
		value T
		kept  error
	)
	refusal := keeper.RunInSavepoint(ctx, func(ctx context.Context) error {
		var applyErr error
		value, kept, applyErr = apply(ctx)
		return applyErr
	})
	if refusal == nil {
		refusal = kept
	}
	response, err := buildStoredResponse(key, status, value, refusal)
	if err != nil {
		return Outcome[T]{}, err
	}
	if err := keeper.SaveIdempotencyResponse(ctx, key, response); err != nil {
		return Outcome[T]{}, err
	}
	return Outcome[T]{Value: value, Refusal: refusal}, nil
}

func buildStoredResponse[T any](key Key, status int, value T, refusal error) (StoredResponse, error) {
	if refusal == nil {
		body, err := json.Marshal(value)
		if err != nil {
			return StoredResponse{}, fmt.Errorf("encode response for replay: %w", err)
		}
		return StoredResponse{RequestHash: key.RequestHash, Status: status, Body: body}, nil
	}
	businessErr, ok := errs.As(refusal)
	if !ok || !isReplayableError(businessErr) {
		return StoredResponse{}, refusal
	}
	body, err := json.Marshal(storedError{Code: businessErr.Code(), Detail: businessErr.Detail()})
	if err != nil {
		return StoredResponse{}, fmt.Errorf("encode error for replay: %w", err)
	}
	return StoredResponse{RequestHash: key.RequestHash, Status: businessErr.Definition().Status, Body: body}, nil
}

func isReplayableError(err *errs.Error) bool {
	status := err.Definition().Status
	return status >= 400 && status < 500 && err.Code() != errs.IdempotencyInProgress.Code && err.Code() != errs.Conflict.Code
}

func replayResponse[T any](key Key, status int, stored StoredResponse) (Outcome[T], error) {
	if stored.RequestHash != key.RequestHash {
		return Outcome[T]{}, errs.New(errs.IdempotencyKeyReused, "")
	}
	if stored.Status == status {
		var value T
		if err := json.Unmarshal(stored.Body, &value); err != nil {
			return Outcome[T]{}, fmt.Errorf("decode stored response: %w", err)
		}
		return Outcome[T]{Value: value, Replayed: true}, nil
	}
	var stErr storedError
	if err := json.Unmarshal(stored.Body, &stErr); err != nil {
		return Outcome[T]{}, fmt.Errorf("decode stored error: %w", err)
	}
	def, ok := errs.Lookup(stErr.Code)
	if !ok {
		return Outcome[T]{}, fmt.Errorf("stored error has unknown code %q", stErr.Code)
	}
	return Outcome[T]{Replayed: true, Refusal: errs.New(def, stErr.Detail)}, nil
}
