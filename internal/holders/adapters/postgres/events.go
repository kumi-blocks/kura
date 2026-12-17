package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"

	"github.com/kumi-blocks/kura/internal/holders/contract"
	"github.com/kumi-blocks/kura/internal/holders/domain"
	"github.com/kumi-blocks/kura/internal/platform/eventactor"
)

func (s *Store) RecordEvent(ctx context.Context, event domain.HolderEvent) error {
	payload, err := json.Marshal(contract.ToHolder(event.Holder))
	if err != nil {
		return fmt.Errorf("holders: encode event payload: %w", err)
	}
	headers, err := eventactor.BuildHeaders(ctx)
	if err != nil {
		return fmt.Errorf("holders: build event headers: %w", err)
	}
	return s.runOperation(ctx, "record_event", func(ctx context.Context, tx pgx.Tx) error {
		return outbox.Write(ctx, tx, outbox.Message{
			AggregateType:    domain.AggregateHolder,
			AggregateID:      event.AggregateID,
			AggregateVersion: event.Version,
			EventType:        "kura." + domain.AggregateHolder + "." + event.Verb + ".v1",
			Topic:            "kura." + domain.AggregateHolder + ".v1",
			Headers:          headers,
			Payload:          payload,
		})
	})
}
