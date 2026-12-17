package postgres

import (
	"context"
	"fmt"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/page"

	"github.com/kumi-blocks/kura/internal/projection/domain"
)

func (s *Store) SaveScheduledTransaction(ctx context.Context, scheduled domain.ScheduledTransaction) error {
	return s.saveSnapshot(ctx, "save_scheduled_transaction",
		`INSERT INTO scheduled_transactions (id, tenant_id, ledger_id, status, external_id, version, body)
		 VALUES ($1, current_setting('kumi.tenant_id')::uuid, $2, $3, $4, $5, $6)
		 ON CONFLICT (id, tenant_id) DO UPDATE
		 SET status = excluded.status, version = excluded.version, body = excluded.body, projected_at = now()
		 WHERE scheduled_transactions.version < excluded.version`,
		scheduled.ID, scheduled.LedgerID, scheduled.Status, scheduled.ExternalID, scheduled.Version, scheduled.Body)
}

func (s *Store) GetScheduledTransaction(ctx context.Context, id ids.UUID) (domain.Snapshot, error) {
	return s.getSnapshot(ctx, "get_scheduled_transaction", fmt.Sprintf("scheduled transaction %s", id),
		`SELECT id, '', version, body FROM scheduled_transactions WHERE id = $1`, id)
}

func (s *Store) ListScheduledTransactions(ctx context.Context, filter domain.ScheduledTransactionFilter, req page.Request) ([]domain.Snapshot, error) {
	return s.listSnapshots(ctx, "list_scheduled_transactions",
		`SELECT id, '', version, body FROM scheduled_transactions
		 WHERE ($1::uuid IS NULL OR id < $1)
		   AND ($2::uuid IS NULL OR ledger_id = $2)
		   AND ($3::text IS NULL OR status = $3)
		   AND ($4::text IS NULL OR external_id = $4)
		 ORDER BY id DESC LIMIT $5`,
		readAfterID(req), filter.LedgerID, filter.Status, filter.ExternalID, req.FetchLimit())
}
