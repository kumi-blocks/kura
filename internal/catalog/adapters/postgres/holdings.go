package postgres

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/catalog/domain"
)

func (s *Store) LockAccountHoldings(ctx context.Context, accountID ids.UUID) (domain.AccountHoldings, error) {
	var holdings domain.AccountHoldings
	err := s.runOperation(ctx, "lock_account_holdings", func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`SELECT count(*) FILTER (WHERE posted <> 0)
			 FROM (SELECT posted FROM balances WHERE account_id = $1 FOR UPDATE) locked`,
			accountID).Scan(&holdings.NonZeroBalances)
		if err != nil {
			return err
		}
		return tx.QueryRow(ctx,
			"SELECT count(*) FROM holds WHERE account_id = $1 AND status = 'pending'",
			accountID).Scan(&holdings.PendingHolds)
	})
	return holdings, err
}
