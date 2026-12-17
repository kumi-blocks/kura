//go:build integration

package integration

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

const (
	insertAccountWithExternalID = `INSERT INTO accounts (id, tenant_id, ledger_id, alias, holder_id, external_id)
SELECT $1, tenant_id, ledger_id, $2, holder_id, 'ext-shared' FROM accounts WHERE alias = 'main'`
	insertHoldWithExternalID = `INSERT INTO holds (id, tenant_id, ledger_id, account_id, asset_code, balance_key, amount, balance_version, external_id)
SELECT $1, tenant_id, ledger_id, id, 'BRL', 'default', 10, 1, 'ext-shared' FROM accounts WHERE alias = 'main'`
)

func TestTenantsInOneSchemaCanShareAnExternalID(t *testing.T) {
	ctx := context.Background()
	for _, tenantID := range []string{seedTenant(t, shared, tenantSchemaA), seedTenant(t, shared, tenantSchemaA)} {
		tx := beginScoped(t, connect(t, shared.appURL), tenantSchemaA, tenantID)
		if _, err := tx.Exec(ctx, insertAccountWithExternalID, ids.NewV7().String(), "shared-ext"); err != nil {
			t.Fatalf("tenant %s account: %v", tenantID, err)
		}
		if _, err := tx.Exec(ctx, insertHoldWithExternalID, ids.NewV7().String()); err != nil {
			t.Fatalf("tenant %s hold: %v", tenantID, err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
}

func TestExternalIDStaysUniqueInsideATenant(t *testing.T) {
	ctx := context.Background()
	tenantID := seedTenant(t, shared, tenantSchemaA)
	conn := connect(t, shared.appURL)
	for _, tc := range []struct {
		constraint string
		insert     string
		args       func() []any
	}{
		{"accounts_external_idx", insertAccountWithExternalID, func() []any { return []any{ids.NewV7().String(), "ext-" + ids.NewV7().String()} }},
		{"holds_external_idx", insertHoldWithExternalID, func() []any { return []any{ids.NewV7().String()} }},
	} {
		tx := beginScoped(t, conn, tenantSchemaA, tenantID)
		if _, err := tx.Exec(ctx, tc.insert, tc.args()...); err != nil {
			t.Fatalf("%s first insert: %v", tc.constraint, err)
		}
		_, err := tx.Exec(ctx, tc.insert, tc.args()...)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23505" || pgErr.ConstraintName != tc.constraint {
			t.Fatalf("%s duplicate: want unique violation on %s, got %v", tc.constraint, tc.constraint, err)
		}
		_ = tx.Rollback(ctx)
	}
}
