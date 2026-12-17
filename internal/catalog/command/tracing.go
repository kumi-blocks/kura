package command

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

var catalogTracer = otel.Tracer("github.com/kumi-blocks/kura/internal/catalog/command")

func startCatalogSpan(ctx context.Context, useCase string) (context.Context, trace.Span) {
	return catalogTracer.Start(ctx, "command."+useCase)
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
