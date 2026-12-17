package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"

	"github.com/kumi-blocks/kura/internal/fees/contract"
	"github.com/kumi-blocks/kura/internal/fees/domain"
	"github.com/kumi-blocks/kura/internal/platform/eventactor"
)

func (s *Store) RecordEvent(ctx context.Context, event domain.FeeEvent) error {
	payload, err := json.Marshal(contract.ToFeePackage(event.Package))
	if err != nil {
		return fmt.Errorf("fees: encode event payload: %w", err)
	}
	headers, err := eventactor.BuildHeaders(ctx)
	if err != nil {
		return fmt.Errorf("fees: build event headers: %w", err)
	}
	return s.runOperation(ctx, "record_event", func(ctx context.Context, tx pgx.Tx) error {
		return outbox.Write(ctx, tx, outbox.Message{
			AggregateType:    domain.AggregateFeePackage,
			AggregateID:      event.AggregateID,
			AggregateVersion: event.Version,
			EventType:        "kura." + domain.AggregateFeePackage + "." + event.Verb + ".v1",
			Topic:            "kura." + domain.AggregateFeePackage + ".v1",
			Headers:          headers,
			Payload:          payload,
		})
	})
}
