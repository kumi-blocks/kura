package query

import (
	"context"

	"github.com/kumi-labs/kumi-core/go/errs"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

var catalogTracer = otel.Tracer("github.com/kumi-labs/core-kura/internal/catalog/query")

func startCatalogSpan(ctx context.Context, useCase string) (context.Context, trace.Span) {
	return catalogTracer.Start(ctx, "query."+useCase)
}

func endCatalogSpan(span trace.Span, err error) {
	if err != nil {
		if _, isDomain := errs.As(err); isDomain {
			span.AddEvent(err.Error())
		} else {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
	}
	span.End()
}

func checkMinVersion(version int64, minVersion *int64) error {
	if minVersion != nil && version < *minVersion {
		return errs.Newf(errs.Conflict, "version %d has not reached min_version %d", version, *minVersion)
	}
	return nil
}
