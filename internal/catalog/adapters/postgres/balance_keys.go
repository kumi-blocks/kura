package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"

	"github.com/kumi-blocks/kura/internal/catalog/domain"
)

func (s *Store) SaveBalanceKey(ctx context.Context, key domain.BalanceKey) (domain.BalanceKey, bool, error) {
	saved := key
	var inserted bool
	err := s.runOperation(ctx, "save_balance_key", func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`INSERT INTO balance_keys (id, tenant_id, account_id, asset_code, key, overdraft_limit)
			 VALUES ($1, current_setting('kumi.tenant_id')::uuid, $2, $3, $4, $5)
			 ON CONFLICT (account_id, asset_code, key, tenant_id) DO UPDATE
			 SET overdraft_limit = EXCLUDED.overdraft_limit, version = balance_keys.version + 1, updated_at = now()
			 RETURNING id, overdraft_limit, version, updated_at, xmax = 0`,
			key.ID, key.AccountID, key.Asset, key.Key, key.OverdraftLimit,
		).Scan(&saved.ID, &saved.OverdraftLimit, &saved.Version, &saved.UpdatedAt, &inserted)
		if isPgError(err, codeForeignKeyViolation) {
			return errs.Newf(domain.ErrUnknownAsset, "asset %s does not exist", key.Asset)
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx,
			`INSERT INTO balances (account_id, asset_code, balance_key, tenant_id)
			 VALUES ($1, $2, $3, current_setting('kumi.tenant_id')::uuid)
			 ON CONFLICT DO NOTHING`,
			key.AccountID, key.Asset, key.Key)
		return err
	})
	return saved, inserted, err
}

func (s *Store) ReadBalanceSnapshot(ctx context.Context, key domain.BalanceKey) (domain.BalanceSnapshot, error) {
	snapshot := domain.BalanceSnapshot{
		AccountID:      key.AccountID,
		Asset:          key.Asset,
		Key:            key.Key,
		OverdraftLimit: key.OverdraftLimit,
	}
	err := s.runOperation(ctx, "read_balance_snapshot", func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`SELECT posted, on_hold, version, updated_at FROM balances
			 WHERE account_id = $1 AND asset_code = $2 AND balance_key = $3`,
			key.AccountID, key.Asset, key.Key,
		).Scan(&snapshot.Posted, &snapshot.OnHold, &snapshot.Version, &snapshot.UpdatedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return errs.Newf(errs.NotFound, "balance %s/%s of account %s not found", key.Asset, key.Key, key.AccountID)
		}
		return err
	})
	return snapshot, err
}
