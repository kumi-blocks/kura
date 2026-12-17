package postgres

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/consumer"
	pgstore "github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/kumi-blocks/kura/internal/projection/domain"
)

const instrumentationName = "github.com/kumi-blocks/kura/internal/projection/adapters/postgres"

var tracer = otel.Tracer(instrumentationName)

type txKey struct{}

// Store reads and writes the read model, in the product's <base>_read schema, one tenant per transaction.
type Store struct {
	db *pgstore.DB
}

var (
	_ domain.Projector                     = (*Store)(nil)
	_ domain.ReadModel                     = (*Store)(nil)
	_ domain.ScheduledTransactionReadModel = (*Store)(nil)
	_ consumer.Deduper                     = (*Store)(nil)
)

func NewStore(db *pgstore.DB) *Store {
	return &Store{db: db}
}

// ProcessOnce records the event in the inbox and runs effect in the same transaction, so an event is
// either applied and recorded or neither. A concurrent delivery of the same event waits on the inbox row.
func (s *Store) ProcessOnce(ctx context.Context, consumerName string, eventID ids.UUID, effect func(context.Context) error) (bool, error) {
	var duplicate bool
	err := s.db.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		duplicate = false
		tag, err := tx.Exec(ctx,
			`INSERT INTO inbox (tenant_id, consumer, event_id)
			 VALUES (current_setting('kumi.tenant_id')::uuid, $1, $2)
			 ON CONFLICT DO NOTHING`, consumerName, eventID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			duplicate = true
			return nil
		}
		return effect(context.WithValue(ctx, txKey{}, tx))
	})
	return duplicate, err
}

var readModelTables = []string{
	"inbox", "transactions", "holds", "statement_entries", "balance_changes", "balances",
	"ledgers", "assets", "accounts", "route_versions", "fee_package_versions", "holders", "scheduled_transactions",
	"daily_closes", "daily_close_parts", "daily_close_balances",
}

// Clear deletes the whole read model of the tenant in ctx, inbox included, so that it can be rebuilt. The
// lock waits for projections in flight and holds new ones until the clear commits.
func (s *Store) Clear(ctx context.Context) error {
	return s.runOperation(ctx, "clear", func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "LOCK TABLE "+strings.Join(readModelTables, ", ")+" IN EXCLUSIVE MODE"); err != nil {
			return err
		}
		for _, table := range readModelTables {
			if _, err := tx.Exec(ctx, "DELETE FROM "+table); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) runOperation(ctx context.Context, operation string, fn func(ctx context.Context, tx pgx.Tx) error) error {
	ctx, span := tracer.Start(ctx, "postgres."+operation, trace.WithSpanKind(trace.SpanKindClient))
	defer span.End()
	err := s.runWithTx(ctx, fn)
	if err != nil {
		if _, isDomain := errs.As(err); isDomain {
			span.AddEvent(err.Error())
		} else {
			span.RecordError(err)
			span.SetStatus(codes.Error, operation)
		}
	}
	return err
}

func (s *Store) runWithTx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	if tx, ok := ctx.Value(txKey{}).(pgx.Tx); ok {
		return fn(ctx, tx)
	}
	return s.db.InTx(ctx, fn)
}

func (s *Store) runReadOperation(ctx context.Context, operation string, fn func(ctx context.Context, tx pgx.Tx) error) error {
	ctx, span := tracer.Start(ctx, "postgres."+operation, trace.WithSpanKind(trace.SpanKindClient))
	defer span.End()
	err := s.db.InTx(ctx, fn, pgstore.WithReadOnly())
	if err != nil {
		if _, isDomain := errs.As(err); isDomain {
			span.AddEvent(err.Error())
		} else {
			span.RecordError(err)
			span.SetStatus(codes.Error, operation)
		}
	}
	return err
}
