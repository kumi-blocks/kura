package command

import (
	"context"
	"net/http"

	"github.com/kumi-blocks/kura/internal/idempotency"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

type idempotentApply[T any] func(ctx context.Context, tx domain.PostingTx) (value T, keptRefusal error, err error)

func runIdempotent[T any](ctx context.Context, store domain.PostingStore, key idempotency.Key, status int, apply idempotentApply[T]) (T, bool, error) {
	var outcome idempotency.Outcome[T]
	err := store.RunInTx(ctx, func(ctx context.Context, tx domain.PostingTx) error {
		var txErr error
		outcome, txErr = idempotency.ApplyOnce(ctx, tx, key, status, func(ctx context.Context) (T, error, error) { return apply(ctx, tx) })
		return txErr
	})
	if err != nil {
		var zero T
		return zero, false, err
	}
	return outcome.Unwrap()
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
