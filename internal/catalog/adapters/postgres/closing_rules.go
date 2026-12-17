package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"go.opentelemetry.io/otel/trace"

	"github.com/kumi-blocks/kura/internal/catalog/catalogapi"
)

const (
	selectLedgerCalendars = `SELECT id, timezone, created_at FROM ledgers ORDER BY id`

	selectNormalSides = `SELECT id, normal_side FROM accounts WHERE id = ANY($1)`
)

var _ catalogapi.ClosingRules = ClosingRules{}

type ClosingRules struct{}

func NewClosingRules() ClosingRules {
	return ClosingRules{}
}

func (ClosingRules) ListLedgerCalendars(ctx context.Context, tx pgx.Tx) (calendars []catalogapi.LedgerCalendar, err error) {
	ctx, span := tracer.Start(ctx, "postgres.list_ledger_calendars", trace.WithSpanKind(trace.SpanKindClient))
	defer func() { endPostingSpan(span, err) }()

	rows, err := tx.Query(ctx, selectLedgerCalendars)
	if err != nil {
		return nil, fmt.Errorf("postgres: read ledgers: %w", err)
	}
	calendars, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (catalogapi.LedgerCalendar, error) {
		var c catalogapi.LedgerCalendar
		scanErr := row.Scan(&c.ID, &c.Timezone, &c.CreatedAt)
		return c, scanErr
	})
	if err != nil {
		return nil, fmt.Errorf("postgres: read ledgers: %w", err)
	}
	return calendars, nil
}

func (ClosingRules) ReadNormalSides(ctx context.Context, tx pgx.Tx, accountIDs []ids.UUID) (sides map[ids.UUID]catalogapi.NormalSide, err error) {
	ctx, span := tracer.Start(ctx, "postgres.read_normal_sides", trace.WithSpanKind(trace.SpanKindClient))
	defer func() { endPostingSpan(span, err) }()

	rows, err := tx.Query(ctx, selectNormalSides, accountIDs)
	if err != nil {
		return nil, fmt.Errorf("postgres: read accounts: %w", err)
	}
	defer rows.Close()
	sides = make(map[ids.UUID]catalogapi.NormalSide, len(accountIDs))
	for rows.Next() {
		var (
			id   ids.UUID
			side catalogapi.NormalSide
		)
		if err := rows.Scan(&id, &side); err != nil {
			return nil, fmt.Errorf("postgres: read account: %w", err)
		}
		sides[id] = side
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("postgres: read accounts: %w", err)
	}
	return sides, nil
}
