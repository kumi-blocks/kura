package postgres

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"

	"github.com/kumi-blocks/kura/internal/catalog/domain"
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
			return errs.Newf(domain.ErrAlreadyExists, "asset %s already exists", asset.Code)
		}
		return err
	})
	return created, err
}

func scanAsset(row pgx.Row) (domain.Asset, error) {
	var a domain.Asset
	err := row.Scan(&a.ID, &a.Code, &a.Name, &a.Scale, &a.Metadata, &a.Version, &a.CreatedAt)
	return a, err
}
