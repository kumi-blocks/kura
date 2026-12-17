//go:build integration

package integration

import (
	"slices"
	"strings"
	"testing"

	"github.com/kumi-blocks/kura/internal/platform/migrate"
)

func TestReadTablesPagedByIDHaveTenantFirstKeys(t *testing.T) {
	conn := connect(t, shared.adminURL)
	want := []string{
		"accounts:tenant_id,id",
		"assets:tenant_id,id",
		"holders:tenant_id,id",
		"holds:tenant_id,id",
		"ledgers:tenant_id,id",
		"scheduled_transactions:tenant_id,id",
		"transactions:tenant_id,id",
	}
	for _, base := range []string{tenantSchemaA, tenantSchemaB} {
		schema := migrate.BuildSchemaName(base, "read")
		got := queryStrings(t, conn, `
			SELECT c.relname || ':' || string_agg(a.attname, ',' ORDER BY k.n)
			FROM pg_index x
			JOIN pg_class c ON c.oid = x.indrelid
			CROSS JOIN LATERAL unnest(x.indkey) WITH ORDINALITY AS k (attnum, n)
			JOIN pg_attribute a ON a.attrelid = x.indrelid AND a.attnum = k.attnum
			WHERE c.relnamespace = $1::regnamespace AND x.indisprimary
			  AND c.relname IN ('transactions', 'holds', 'scheduled_transactions', 'ledgers', 'assets', 'accounts', 'holders')
			GROUP BY c.relname ORDER BY 1`, schema)
		if !slices.Equal(got, want) {
			t.Errorf("%s: want primary keys %v, got %v", schema, want, got)
		}
	}
}

func TestReadTransactionPageWalksTheTenantFirstKey(t *testing.T) {
	conn := connect(t, shared.adminURL)
	schema := migrate.BuildSchemaName(tenantSchemaA, "read")
	plan := strings.Join(queryStrings(t, conn, `EXPLAIN (COSTS OFF) SELECT id FROM `+schema+`.transactions
		WHERE tenant_id = '00000000-0000-0000-0000-000000000001' ORDER BY id DESC LIMIT 51`), "\n")
	if !strings.Contains(plan, "transactions_pkey") || !strings.Contains(plan, "Index Cond: (tenant_id =") {
		t.Errorf("want the page to walk transactions_pkey by tenant_id, got\n%s", plan)
	}
}
