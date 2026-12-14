package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-labs/kumi-core/go/errs"
	"github.com/kumi-labs/kumi-core/go/ids"
	"github.com/kumi-labs/kumi-core/go/page"

	"github.com/kumi-labs/core-kura/internal/catalog/domain"
)

const ledgerColumns = "id, name, metadata, version, created_at"

func (s *Store) CreateLedger(ctx context.Context, ledger domain.Ledger) (domain.Ledger, error) {
	var created domain.Ledger
	err := s.runOperation(ctx, "create_ledger", func(ctx context.Context, tx pgx.Tx) error {
		row := tx.QueryRow(ctx,
			`INSERT INTO ledgers (id, tenant_id, name, metadata)
			 VALUES ($1, current_setting('kumi.tenant_id')::uuid, $2, $3)
			 RETURNING `+ledgerColumns,
			ledger.ID, ledger.Name, nonNilMetadata(ledger.Metadata))
		var err error
		created, err = scanLedger(row)
		if isPgError(err, codeUniqueViolation) {
			return errs.Newf(errs.Conflict, "a ledger named %q already exists", ledger.Name)
		}
		return err
	})
	return created, err
}

func (s *Store) GetLedger(ctx context.Context, id ids.UUID) (domain.Ledger, error) {
	var ledger domain.Ledger
	err := s.runOperation(ctx, "get_ledger", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		ledger, err = scanLedger(tx.QueryRow(ctx, "SELECT "+ledgerColumns+" FROM ledgers WHERE id = $1", id))
		if errors.Is(err, pgx.ErrNoRows) {
			return errs.Newf(errs.NotFound, "ledger %s not found", id)
		}
		return err
	})
	return ledger, err
}

func (s *Store) ListLedgers(ctx context.Context, req page.Request) ([]domain.Ledger, error) {
	var result []domain.Ledger
	err := s.runOperation(ctx, "list_ledgers", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT `+ledgerColumns+` FROM ledgers
			 WHERE ($1::uuid IS NULL OR id < $1)
			 ORDER BY id DESC LIMIT $2`,
			readAfterID(req), req.FetchLimit())
		if err != nil {
			return err
		}
		result, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Ledger, error) { return scanLedger(row) })
		return err
	})
	return result, err
}

func scanLedger(row pgx.Row) (domain.Ledger, error) {
	var l domain.Ledger
	err := row.Scan(&l.ID, &l.Name, &l.Metadata, &l.Version, &l.CreatedAt)
	return l, err
}
