package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-labs/kumi-core/go/errs"
	"github.com/kumi-labs/kumi-core/go/ids"
	"github.com/kumi-labs/kumi-core/go/page"

	"github.com/kumi-labs/core-kura/internal/holders/domain"
)

const holderColumns = "id, document, type, name, status, metadata, version, created_at"

func (s *Store) CreateHolder(ctx context.Context, holder domain.Holder) (domain.Holder, error) {
	var created domain.Holder
	err := s.runOperation(ctx, "create_holder", func(ctx context.Context, tx pgx.Tx) error {
		row := tx.QueryRow(ctx,
			`INSERT INTO holders (id, tenant_id, document, type, name, status, metadata)
			 VALUES ($1, current_setting('kumi.tenant_id')::uuid, $2, $3, $4, $5, $6)
			 RETURNING `+holderColumns,
			holder.ID, holder.Document.Number(), holder.Type, holder.Name, holder.Status, nonNilMetadata(holder.Metadata))
		var err error
		created, err = scanHolder(row)
		if isPgError(err, codeUniqueViolation) {
			return errs.New(errs.Conflict, "a holder with this document already exists")
		}
		return err
	})
	return created, err
}

func (s *Store) GetHolder(ctx context.Context, id ids.UUID) (domain.Holder, error) {
	return s.selectHolder(ctx, "get_holder", "SELECT "+holderColumns+" FROM holders WHERE id = $1", id)
}

func (s *Store) LockHolder(ctx context.Context, id ids.UUID) (domain.Holder, error) {
	return s.selectHolder(ctx, "lock_holder", "SELECT "+holderColumns+" FROM holders WHERE id = $1 FOR UPDATE", id)
}

func (s *Store) CheckHolderExists(ctx context.Context, id ids.UUID) error {
	return s.runOperation(ctx, "check_holder_exists", func(ctx context.Context, tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM holders WHERE id = $1)", id).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return errs.Newf(errs.NotFound, "holder %s not found", id)
		}
		return nil
	})
}

func (s *Store) selectHolder(ctx context.Context, operation, query string, id ids.UUID) (domain.Holder, error) {
	var holder domain.Holder
	err := s.runOperation(ctx, operation, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		holder, err = scanHolder(tx.QueryRow(ctx, query, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return errs.Newf(errs.NotFound, "holder %s not found", id)
		}
		return err
	})
	return holder, err
}

func (s *Store) ListHolders(ctx context.Context, filter domain.HolderFilter, req page.Request) ([]domain.Holder, error) {
	var result []domain.Holder
	err := s.runOperation(ctx, "list_holders", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT `+holderColumns+` FROM holders
			 WHERE ($1::uuid IS NULL OR id < $1)
			   AND ($2::text IS NULL OR type = $2)
			   AND ($3::text IS NULL OR status = $3)
			 ORDER BY id DESC LIMIT $4`,
			readAfterID(req), filter.Type, filter.Status, req.FetchLimit())
		if err != nil {
			return err
		}
		result, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Holder, error) { return scanHolder(row) })
		return err
	})
	return result, err
}

func (s *Store) UpdateHolder(ctx context.Context, holder domain.Holder) (domain.Holder, error) {
	var updated domain.Holder
	err := s.runOperation(ctx, "update_holder", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		updated, err = scanHolder(tx.QueryRow(ctx,
			`UPDATE holders
			 SET name = $3, status = $4, metadata = $5, version = version + 1, updated_at = now()
			 WHERE id = $1 AND version = $2
			 RETURNING `+holderColumns,
			holder.ID, holder.Version, holder.Name, holder.Status, nonNilMetadata(holder.Metadata)))
		if errors.Is(err, pgx.ErrNoRows) {
			return errs.Newf(errs.Conflict, "holder %s changed concurrently", holder.ID)
		}
		return err
	})
	return updated, err
}

func scanHolder(row pgx.Row) (domain.Holder, error) {
	var h domain.Holder
	var document string
	err := row.Scan(&h.ID, &document, &h.Type, &h.Name, &h.Status, &h.Metadata, &h.Version, &h.CreatedAt)
	h.Document = domain.RestoreDocument(document)
	return h, err
}
