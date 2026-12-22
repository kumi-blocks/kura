package query

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/kumi-blocks/kura/internal/errcodes"
)

var projectionTracer = otel.Tracer("github.com/kumi-blocks/kura/internal/projection/query")

func startQuerySpan(ctx context.Context, useCase string) (context.Context, trace.Span) {
	return projectionTracer.Start(ctx, "query."+useCase)
}

func endQuerySpan(span trace.Span, err error) {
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
		return errs.Newf(errcodes.MinVersionNotReached, "the projection has not reached min_version %d (at %d)", *minVersion, version)
	}
	return nil
}

// explainMissing reports a resource that is not projected yet as a lagging projection when the caller
// asked for a version, since a write that returned that version has already happened.
func explainMissing(err error, minVersion *int64) error {
	if minVersion != nil && errs.HasCode(err, errs.NotFound) {
		return errs.Newf(errcodes.MinVersionNotReached, "the projection has not reached min_version %d", *minVersion)
	}
	return err
}
