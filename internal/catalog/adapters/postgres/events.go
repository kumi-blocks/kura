package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"

	"github.com/kumi-blocks/kura/internal/catalog/contract"
	"github.com/kumi-blocks/kura/internal/catalog/domain"
	"github.com/kumi-blocks/kura/internal/platform/eventactor"
)

func (s *Store) RecordEvent(ctx context.Context, event domain.CatalogEvent) error {
	payload, err := buildPayload(event.Subject)
	if err != nil {
		return err
	}
	headers, err := eventactor.BuildHeaders(ctx)
	if err != nil {
		return fmt.Errorf("catalog: build event headers: %w", err)
	}
	return s.runOperation(ctx, "record_event", func(ctx context.Context, tx pgx.Tx) error {
		return outbox.Write(ctx, tx, outbox.Message{
			AggregateType:    event.AggregateType,
			AggregateID:      event.AggregateID,
			AggregateVersion: event.Version,
			EventType:        "kura." + event.AggregateType + "." + event.Verb + ".v1",
			Topic:            "kura." + event.AggregateType + ".v1",
			Headers:          headers,
			Payload:          payload,
		})
	})
}

func buildPayload(subject any) ([]byte, error) {
	var body any
	switch v := subject.(type) {
	case domain.Ledger:
		body = contract.ToLedger(v)
	case domain.Asset:
		body = contract.ToAsset(v)
	case domain.Account:
		body = contract.ToAccount(v)
	case domain.BalanceSnapshot:
		body = contract.ToBalance(v)
	case domain.Route:
		body = contract.ToRoute(v)
	default:
		return nil, fmt.Errorf("catalog: no event payload for %T", subject)
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("catalog: encode event payload: %w", err)
	}
	return payload, nil
}
