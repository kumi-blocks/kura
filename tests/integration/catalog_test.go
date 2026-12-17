//go:build integration

package integration

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

const codeCheckViolation = "23514"

func TestAssetCodeFollowsKumiCore(t *testing.T) {
	ctx := context.Background()
	tenantID := ids.NewV7().String()
	cases := map[string]bool{
		"BRL": true, "B2": true, "ABCDEFGHIJKLMNOP": true,
		"B": false, "2BRL": false, "BR_L": false, "brl": false, "ABCDEFGHIJKLMNOPQ": false,
	}
	for code, valid := range cases {
		tx := beginScoped(t, connect(t, shared.appURL), tenantSchemaA, tenantID)
		_, err := tx.Exec(ctx, "INSERT INTO assets (id, tenant_id, code, name, scale) VALUES ($1, $2, $3, 'x', 2)", ids.NewV7().String(), tenantID, code)
		var pgErr *pgconn.PgError
		rejected := errors.As(err, &pgErr) && pgErr.Code == codeCheckViolation
		if valid && err != nil || !valid && !rejected {
			t.Errorf("code %q: valid=%v, err=%v", code, valid, err)
		}
	}
}

func TestLedgersAndAssetsStartAtVersionOne(t *testing.T) {
	tenantID := seedTenant(t, shared, tenantSchemaA)
	tx := beginScoped(t, connect(t, shared.appURL), tenantSchemaA, tenantID)
	for _, table := range []string{"ledgers", "assets"} {
		var version int64
		if err := tx.QueryRow(context.Background(), "SELECT version FROM "+table).Scan(&version); err != nil {
			t.Fatal(err)
		}
		if version != 1 {
			t.Errorf("%s version = %d", table, version)
		}
	}
}
