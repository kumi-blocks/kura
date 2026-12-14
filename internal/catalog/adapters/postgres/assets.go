package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-labs/kumi-core/go/errs"
	"github.com/kumi-labs/kumi-core/go/page"

	"github.com/kumi-labs/core-kura/internal/catalog/domain"
)

const assetColumns = "id, code, name, scale, metadata, version, created_at"

func (s *Store) CreateAsset(ctx context.Context, asset domain.Asset) (domain.Asset, error) {
	var created domain.Asset
	err := s.runOperation(ctx, "create_asset", func(ctx context.Context, tx pgx.Tx) error {
		row := tx.QueryRow(ctx,
			`INSERT INTO assets (id, tenant_id, code, name, scale, metadata)
			 VALUES ($1, current_setting('kumi.tenant_id')::uuid, $2, $3, $4, $5)
			 RETURNING `+assetColumns,
			asset.ID, asset.Code, asset.Name, asset.Scale, nonNilMetadata(asset.Metadata))
		var err error
		created, err = scanAsset(row)
		if isPgError(err, codeUniqueViolation) {
			return errs.Newf(errs.Conflict, "asset %s already exists", asset.Code)
		}
		return err
	})
	return created, err
}

func (s *Store) GetAsset(ctx context.Context, code string) (domain.Asset, error) {
	var asset domain.Asset
	err := s.runOperation(ctx, "get_asset", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		asset, err = scanAsset(tx.QueryRow(ctx, "SELECT "+assetColumns+" FROM assets WHERE code = $1", code))
		if errors.Is(err, pgx.ErrNoRows) {
			return errs.Newf(errs.NotFound, "asset %s not found", code)
		}
		return err
	})
	return asset, err
}

func (s *Store) ListAssets(ctx context.Context, req page.Request) ([]domain.Asset, error) {
	var result []domain.Asset
	err := s.runOperation(ctx, "list_assets", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT `+assetColumns+` FROM assets
			 WHERE ($1::uuid IS NULL OR id < $1)
			 ORDER BY id DESC LIMIT $2`,
			readAfterID(req), req.FetchLimit())
		if err != nil {
			return err
		}
		result, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Asset, error) { return scanAsset(row) })
		return err
	})
	return result, err
}

func scanAsset(row pgx.Row) (domain.Asset, error) {
	var a domain.Asset
	err := row.Scan(&a.ID, &a.Code, &a.Name, &a.Scale, &a.Metadata, &a.Version, &a.CreatedAt)
	return a, err
}
