package projector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-events/go/consumer"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/twmb/franz-go/pkg/kgo"
)

type ReadModelCleaner interface {
	Clear(ctx context.Context) error
}

type EventLog interface {
	ReadAll(ctx context.Context, topics []string, fn func(ctx context.Context, record *kgo.Record) error) error
}

type ReprojectResult struct {
	Applied int
	Skipped int
}

// Reproject deletes the read model of one tenant and rebuilds it from the event log. It is safe while the
// live projector runs: both record events in the same inbox, so each event is applied once after the clear.
type Reproject struct {
	cleaner   ReadModelCleaner
	deduper   consumer.Deduper
	projector *Projector
	log       EventLog
	logger    *slog.Logger
}

func NewReproject(cleaner ReadModelCleaner, deduper consumer.Deduper, projector *Projector, log EventLog, logger *slog.Logger) *Reproject {
	return &Reproject{cleaner: cleaner, deduper: deduper, projector: projector, log: log, logger: logger}
}

func (r *Reproject) Execute(ctx context.Context, tenant tenancy.Tenant) (ReprojectResult, error) {
	var result ReprojectResult
	ctx = tenancy.WithTenant(ctx, tenant)
	if err := r.cleaner.Clear(ctx); err != nil {
		return result, fmt.Errorf("clear read model: %w", err)
	}
	r.logger.InfoContext(ctx, "read model cleared", "tenant_id", tenant.ID.String())
	err := r.log.ReadAll(ctx, Topics, func(ctx context.Context, record *kgo.Record) error {
		applied, err := r.applyRecord(ctx, tenant, record)
		if err != nil {
			return err
		}
		if applied {
			result.Applied++
		} else {
			result.Skipped++
		}
		return nil
	})
	return result, err
}

func (r *Reproject) applyRecord(ctx context.Context, tenant tenancy.Tenant, record *kgo.Record) (bool, error) {
	event, err := cloudevent.ParseRecord(record)
	if err != nil {
		r.logger.WarnContext(ctx, "unreadable event skipped", "topic", record.Topic, "partition", record.Partition, "offset", record.Offset, "error", err)
		return false, nil
	}
	if event.TenantID != tenant.ID {
		return false, nil
	}
	duplicate, err := r.deduper.ProcessOnce(ctx, ConsumerName, event.ID, func(ctx context.Context) error {
		return r.projector.HandleEvent(ctx, event)
	})
	if err != nil {
		if errors.Is(err, ErrInvalidEvent) {
			r.logger.WarnContext(ctx, "event skipped", "event_id", event.ID.String(), "event_type", event.Type, "error", err)
			return false, nil
		}
		return false, fmt.Errorf("apply event %s: %w", event.ID, err)
	}
	return !duplicate, nil
}
