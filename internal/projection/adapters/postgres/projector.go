package postgres

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/kumi-labs/core-kura/internal/projection/domain"
)

func (s *Store) SaveTransaction(ctx context.Context, transaction domain.Transaction) error {
	return s.runOperation(ctx, "save_transaction", func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`INSERT INTO transactions (id, tenant_id, version, body, created_at)
			 VALUES ($1, current_setting('kumi.tenant_id')::uuid, $2, $3, $4)
			 ON CONFLICT (id, tenant_id) DO UPDATE
			 SET version = excluded.version, body = excluded.body, projected_at = now()
			 WHERE transactions.version < excluded.version`,
			transaction.ID, transaction.Version, transaction.Body, transaction.CreatedAt)
		return err
	})
}

func (s *Store) SaveHold(ctx context.Context, hold domain.Hold) error {
	return s.runOperation(ctx, "save_hold", func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`INSERT INTO holds (id, tenant_id, version, account_id, status, external_id, body, created_at)
			 VALUES ($1, current_setting('kumi.tenant_id')::uuid, $2, $3, $4, $5, $6, $7)
			 ON CONFLICT (id, tenant_id) DO UPDATE
			 SET version = excluded.version, status = excluded.status, body = excluded.body, projected_at = now()
			 WHERE holds.version < excluded.version`,
			hold.ID, hold.Version, hold.AccountID, hold.Status, hold.ExternalID, hold.Body, hold.CreatedAt)
		return err
	})
}

func (s *Store) AddStatementEntries(ctx context.Context, entries []domain.StatementEntry) error {
	return s.runOperation(ctx, "add_statement_entries", func(ctx context.Context, tx pgx.Tx) error {
		batch := &pgx.Batch{}
		for _, e := range entries {
			batch.Queue(
				`INSERT INTO statement_entries (account_id, asset_code, balance_key, version, tenant_id, entry_id, transaction_id,
				                                kind, direction, amount, balance_before, balance_after, description, created_at)
				 VALUES ($1, $2, $3, $4, current_setting('kumi.tenant_id')::uuid, $5, $6, $7, $8, $9, $10, $11, $12, $13)
				 ON CONFLICT DO NOTHING`,
				e.AccountID, e.Asset, e.BalanceKey, e.Version, e.EntryID, e.TransactionID,
				e.Kind, e.Direction, e.Amount, e.BalanceBefore, e.BalanceAfter, e.Description, e.CreatedAt)
		}
		return tx.SendBatch(ctx, batch).Close()
	})
}

// ApplyBalanceChanges locks each balance before recording its change, in a fixed order, so that the
// statements after the lock see every change committed by a concurrent projection of the same balance.
// The balance version only moves over a contiguous run of recorded versions: a version that arrives
// before an older one waits in balance_changes until the gap is filled.
func (s *Store) ApplyBalanceChanges(ctx context.Context, changes []domain.BalanceChange) error {
	sorted := slices.Clone(changes)
	slices.SortFunc(sorted, compareChanges)
	return s.runOperation(ctx, "apply_balance_changes", func(ctx context.Context, tx pgx.Tx) error {
		for _, change := range sorted {
			if err := applyBalanceChange(ctx, tx, change); err != nil {
				return err
			}
		}
		return nil
	})
}

func applyBalanceChange(ctx context.Context, tx pgx.Tx, c domain.BalanceChange) error {
	if err := lockBalance(ctx, tx, c.BalanceRef, c.ChangedAt); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx,
		`INSERT INTO balance_changes (account_id, asset_code, balance_key, version, source_id, tenant_id, posted_after, on_hold_delta, changed_at)
		 VALUES ($1, $2, $3, $4, $5, current_setting('kumi.tenant_id')::uuid, $6, $7, $8)
		 ON CONFLICT DO NOTHING`,
		c.AccountID, c.Asset, c.BalanceKey, c.Version, c.SourceID, c.PostedAfter, c.OnHoldDelta, c.ChangedAt)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	_, err = tx.Exec(ctx,
		`UPDATE balances
		 SET posted = CASE WHEN $4::bigint IS NOT NULL AND $5 >= posted_version THEN $4 ELSE posted END,
		     posted_version = CASE WHEN $4::bigint IS NOT NULL THEN greatest(posted_version, $5) ELSE posted_version END,
		     on_hold = on_hold + $6,
		     updated_at = greatest(updated_at, $7)
		 WHERE account_id = $1 AND asset_code = $2 AND balance_key = $3`,
		c.AccountID, c.Asset, c.BalanceKey, c.PostedAfter, c.Version, c.OnHoldDelta, c.ChangedAt)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx,
		`UPDATE balances b
		 SET version = coalesce((
		     SELECT min(c.version) FROM balance_changes c
		     WHERE c.account_id = b.account_id AND c.asset_code = b.asset_code AND c.balance_key = b.balance_key
		       AND c.version > b.version
		       AND NOT EXISTS (SELECT 1 FROM balance_changes n
		                       WHERE n.account_id = c.account_id AND n.asset_code = c.asset_code
		                         AND n.balance_key = c.balance_key AND n.version = c.version + 1)
		       AND EXISTS (SELECT 1 FROM balance_changes f
		                   WHERE f.account_id = b.account_id AND f.asset_code = b.asset_code
		                     AND f.balance_key = b.balance_key AND f.version = b.version + 1)
		 ), b.version)
		 WHERE b.account_id = $1 AND b.asset_code = $2 AND b.balance_key = $3`,
		c.AccountID, c.Asset, c.BalanceKey)
	return err
}

func lockBalance(ctx context.Context, tx pgx.Tx, ref domain.BalanceRef, changedAt time.Time) error {
	if _, err := tx.Exec(ctx,
		`INSERT INTO balances (account_id, asset_code, balance_key, tenant_id, updated_at)
		 VALUES ($1, $2, $3, current_setting('kumi.tenant_id')::uuid, $4)
		 ON CONFLICT DO NOTHING`,
		ref.AccountID, ref.Asset, ref.BalanceKey, changedAt); err != nil {
		return err
	}
	_, err := tx.Exec(ctx,
		`SELECT 1 FROM balances WHERE account_id = $1 AND asset_code = $2 AND balance_key = $3 FOR UPDATE`,
		ref.AccountID, ref.Asset, ref.BalanceKey)
	return err
}

func (s *Store) SetOverdraftLimit(ctx context.Context, limit domain.OverdraftLimit) error {
	return s.runOperation(ctx, "set_overdraft_limit", func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`INSERT INTO balances (account_id, asset_code, balance_key, tenant_id, overdraft_limit, overdraft_version)
			 VALUES ($1, $2, $3, current_setting('kumi.tenant_id')::uuid, $4, $5)
			 ON CONFLICT (account_id, asset_code, balance_key, tenant_id) DO UPDATE
			 SET overdraft_limit = excluded.overdraft_limit, overdraft_version = excluded.overdraft_version,
			     updated_at = greatest(balances.updated_at, now())
			 WHERE balances.overdraft_version < excluded.overdraft_version`,
			limit.AccountID, limit.Asset, limit.BalanceKey, limit.Limit, limit.Version)
		return err
	})
}

func compareChanges(a, b domain.BalanceChange) int {
	return cmp.Or(
		slices.Compare(a.AccountID[:], b.AccountID[:]),
		strings.Compare(a.Asset, b.Asset),
		strings.Compare(a.BalanceKey, b.BalanceKey),
		cmp.Compare(a.Version, b.Version),
	)
}
