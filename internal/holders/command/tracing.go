package command

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

var holderTracer = otel.Tracer("github.com/kumi-blocks/kura/internal/holders/command")

func startHolderSpan(ctx context.Context, useCase string) (context.Context, trace.Span) {
	return holderTracer.Start(ctx, "command."+useCase)
}

func endHolderSpan(span trace.Span, err error) {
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
