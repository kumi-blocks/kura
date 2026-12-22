package postgres

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"

	"github.com/kumi-blocks/kura/internal/catalog/domain"
)

const ledgerColumns = "id, name, timezone, metadata, version, created_at"

func (s *Store) CreateLedger(ctx context.Context, ledger domain.Ledger) (domain.Ledger, error) {
	var created domain.Ledger
	err := s.runOperation(ctx, "create_ledger", func(ctx context.Context, tx pgx.Tx) error {
		row := tx.QueryRow(ctx,
			`INSERT INTO ledgers (id, tenant_id, name, timezone, metadata)
			 VALUES ($1, current_setting('kumi.tenant_id')::uuid, $2, $3, $4)
			 RETURNING `+ledgerColumns,
			ledger.ID, ledger.Name, ledger.Timezone, nonNilMetadata(ledger.Metadata))
		var err error
		created, err = scanLedger(row)
		if isPgError(err, codeUniqueViolation) {
			return errs.Newf(domain.ErrAlreadyExists, "a ledger named %q already exists", ledger.Name)
		}
		return err
	})
	return created, err
}

func scanLedger(row pgx.Row) (domain.Ledger, error) {
	var l domain.Ledger
	err := row.Scan(&l.ID, &l.Name, &l.Timezone, &l.Metadata, &l.Version, &l.CreatedAt)
	return l, err
}
