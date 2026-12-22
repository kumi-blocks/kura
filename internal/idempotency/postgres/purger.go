package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	pgstore "github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

const deleteExpiredKeys = `WITH expired AS MATERIALIZED (
    SELECT tenant_id, operation, key
    FROM idempotency_keys
    WHERE tenant_id = $1 AND expires_at <= now()
    ORDER BY expires_at
    LIMIT $2
    FOR UPDATE SKIP LOCKED
)
DELETE FROM idempotency_keys k
USING expired e
WHERE k.tenant_id = e.tenant_id AND k.operation = e.operation AND k.key = e.key`

// Purger deletes the answers past their retention. Nothing reads them, but they are copies of customer data.
type Purger struct {
	db    *pgstore.DB
	batch int
}

func NewPurger(db *pgstore.DB, batch int) *Purger {
	return &Purger{db: db, batch: batch}
}

// PurgeTenant deletes every expired key of tenant, one transaction per batch.
func (p *Purger) PurgeTenant(ctx context.Context, tenant tenancy.Tenant) (int64, error) {
	ctx = tenancy.WithTenant(ctx, tenant)
	var purged int64
	for {
		var deleted int64
		err := p.db.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, deleteExpiredKeys, tenant.ID, p.batch)
			deleted = tag.RowsAffected()
			return err
		})
		if err != nil {
			return purged, fmt.Errorf("postgres: delete expired idempotency keys: %w", err)
		}
		purged += deleted
		if deleted < int64(p.batch) {
			return purged, nil
		}
	}
}
