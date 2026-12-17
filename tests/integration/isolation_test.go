//go:build integration

package integration

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	pgstore "github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/kumi-blocks/kura/internal/platform/migrate"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

const codeInsufficientPrivilege = "42501"

const seedTemplate = `
INSERT INTO ledgers (id, tenant_id, name) VALUES ('{ledger}', '{tenant}', 'main');
INSERT INTO assets (id, tenant_id, code, name, scale) VALUES ('{asset}', '{tenant}', 'BRL', 'Real', 2);
INSERT INTO holders (id, tenant_id, document, type, name) VALUES ('{holder}', '{tenant}', '52998224725', 'individual', 'Maria');
INSERT INTO accounts (id, tenant_id, ledger_id, alias, holder_id) VALUES ('{account}', '{tenant}', '{ledger}', 'main', '{holder}');
INSERT INTO balance_keys (id, tenant_id, account_id, asset_code) VALUES ('{balancekey}', '{tenant}', '{account}', 'BRL');
INSERT INTO accounting_routes (id, tenant_id, ledger_id, code, legs) VALUES ('{route}', '{tenant}', '{ledger}', 'pix.out', '[]');
INSERT INTO balances (account_id, asset_code, balance_key, tenant_id) VALUES ('{account}', 'BRL', 'default', '{tenant}');
INSERT INTO transactions (id, created_at, tenant_id, ledger_id, type) VALUES ('{transaction}', '{at}', '{tenant}', '{ledger}', 'posting');
INSERT INTO entries (id, created_at, tenant_id, transaction_id, seq, account_id, asset_code, balance_key, direction, amount)
    VALUES ('{entry}', '{at}', '{tenant}', '{transaction}', 0, '{account}', 'BRL', 'default', 'credit', 100);
INSERT INTO operations (id, created_at, tenant_id, transaction_id, entry_id, account_id, asset_code, balance_key,
        posted_before, posted_after, on_hold_before, on_hold_after, balance_version)
    VALUES ('{operation}', '{at}', '{tenant}', '{transaction}', '{entry}', '{account}', 'BRL', 'default', 0, 100, 0, 0, 1);
INSERT INTO transaction_external_ids (tenant_id, external_id, transaction_id) VALUES ('{tenant}', 'ext-1', '{transaction}');
INSERT INTO holds (id, tenant_id, ledger_id, account_id, asset_code, balance_key, amount, balance_version)
    VALUES ('{hold}', '{tenant}', '{ledger}', '{account}', 'BRL', 'default', 10, 1);
INSERT INTO idempotency_keys (tenant_id, operation, key, request_hash, expires_at)
    VALUES ('{tenant}', 'POST /v1/transactions', 'k1', sha256('body'), now() + interval '1 day');
INSERT INTO outbox (id, tenant_id, aggregate_type, aggregate_id, aggregate_version, event_type, topic, payload)
    VALUES ('{outbox}', '{tenant}', 'account', '{account}', 1, 'account.created', 'kumi.account', '{}');
`

func buildSeed(tenantID string) string {
	names := []string{"holder", "ledger", "asset", "account", "balancekey", "route", "transaction", "entry", "operation", "hold", "outbox"}
	pairs := make([]string, 0, 2*len(names)+4)
	pairs = append(pairs, "{tenant}", tenantID, "{at}", "2026-12-13T12:00:00Z")
	for _, name := range names {
		pairs = append(pairs, "{"+name+"}", ids.NewV7().String())
	}
	return strings.NewReplacer(pairs...).Replace(seedTemplate)
}

func connect(t *testing.T, databaseURL string) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

func queryStrings(t *testing.T, conn *pgx.Conn, sql string, args ...any) []string {
	t.Helper()
	rows, err := conn.Query(context.Background(), sql, args...)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func listTableSchemas(t *testing.T, conn *pgx.Conn) []string {
	t.Helper()
	return queryStrings(t, conn, `
		SELECT DISTINCT schemaname::text FROM pg_tables
		WHERE schemaname NOT IN ('pg_catalog', 'information_schema') ORDER BY 1`)
}

func listTenantSchemas(base string) []string {
	schemas := make([]string, 0, len(migrate.Groups))
	for _, group := range migrate.Groups {
		schemas = append(schemas, migrate.BuildSchemaName(base, group))
	}
	return schemas
}

// listRelations lists every table and partition of the tenant's schemas, the read model included.
func listRelations(t *testing.T, conn *pgx.Conn, base string) []string {
	t.Helper()
	return queryStrings(t, conn, `
		SELECT c.relnamespace::regnamespace::text || '.' || c.relname FROM pg_class c
		WHERE c.relnamespace::regnamespace::text = ANY($1)
		  AND c.relkind IN ('r', 'p') AND c.relname <> 'goose_db_version'
		ORDER BY 1`, listTenantSchemas(base))
}

func assertMigrated(t *testing.T, conn *pgx.Conn, base string) {
	t.Helper()
	relations := listRelations(t, conn, base)
	for group, names := range groupTables {
		for _, table := range names {
			if want := migrate.BuildSchemaName(base, group) + "." + table; !slices.Contains(relations, want) {
				t.Errorf("missing table %s", want)
			}
		}
	}
	unprotected := queryStrings(t, conn, `
		SELECT c.relnamespace::regnamespace::text || '.' || c.relname FROM pg_class c
		WHERE c.relnamespace::regnamespace::text = ANY($1)
		  AND c.relkind IN ('r', 'p') AND c.relname <> 'goose_db_version'
		  AND NOT (c.relrowsecurity AND c.relforcerowsecurity
		           AND EXISTS (SELECT 1 FROM pg_policy p WHERE p.polrelid = c.oid))`, listTenantSchemas(base))
	if len(unprotected) != 0 {
		t.Errorf("%s has tables without forced RLS: %v", base, unprotected)
	}
	openWithoutTenant := queryStrings(t, conn, `
		SELECT c.relnamespace::regnamespace::text || '.' || c.relname || '.' || p.polname FROM pg_policy p
		JOIN pg_class c ON c.oid = p.polrelid
		WHERE c.relnamespace::regnamespace::text = ANY($1)
		  AND (pg_get_expr(p.polqual, p.polrelid) IS DISTINCT FROM $2
		       OR pg_get_expr(p.polwithcheck, p.polrelid) IS DISTINCT FROM $2)`, listTenantSchemas(base), scopedPolicy)
	if len(openWithoutTenant) != 0 {
		t.Errorf("%s has policies that do not fail closed without kumi.tenant_id: %v", base, openWithoutTenant)
	}
}

const scopedPolicy = "(tenant_id = (NULLIF(current_setting('kumi.tenant_id'::text, true), ''::text))::uuid)"

func buildSearchPath(base string) string {
	return migrate.BuildSchemaName(base, "ledger") + "," + migrate.BuildSchemaName(base, "catalog") + "," + migrate.BuildSchemaName(base, "holders")
}

func beginScoped(t *testing.T, conn *pgx.Conn, base, tenantID string) pgx.Tx {
	t.Helper()
	ctx := context.Background()
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	if _, err := tx.Exec(ctx, "SELECT set_config('search_path', $1, true)", buildSearchPath(base)); err != nil {
		t.Fatal(err)
	}
	if tenantID != "" {
		if _, err := tx.Exec(ctx, "SELECT set_config('kumi.tenant_id', $1, true)", tenantID); err != nil {
			t.Fatal(err)
		}
	}
	return tx
}

func seedTenant(t *testing.T, db database, schema string) string {
	t.Helper()
	ctx := context.Background()
	tenantID := ids.NewV7().String()
	tx := beginScoped(t, connect(t, db.appURL), schema, tenantID)
	if _, err := tx.Exec(ctx, buildSeed(tenantID)); err != nil {
		t.Fatalf("seed %s: %v", schema, err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return tenantID
}

func countRows(t *testing.T, tx pgx.Tx, relation string) int {
	t.Helper()
	var n int
	if err := tx.QueryRow(context.Background(), "SELECT count(*) FROM "+relation).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", relation, err)
	}
	return n
}

func assertDenied(t *testing.T, err error) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != codeInsufficientPrivilege {
		t.Errorf("want row level security violation, got %v", err)
	}
}

func TestTenantCannotReachRowsOfAnother(t *testing.T) {
	ctx := context.Background()
	owner := seedTenant(t, shared, tenantSchemaA)
	intruder := seedTenant(t, shared, tenantSchemaB)
	relations := listRelations(t, connect(t, shared.adminURL), tenantSchemaA)

	ownerTx := beginScoped(t, connect(t, shared.appURL), tenantSchemaA, owner)
	for _, names := range groupTables {
		for _, table := range names {
			if countRows(t, ownerTx, table) == 0 {
				t.Errorf("owner sees no rows in %s", table)
			}
		}
	}

	intruderTx := beginScoped(t, connect(t, shared.appURL), tenantSchemaA, intruder)
	for _, relation := range relations {
		if n := countRows(t, intruderTx, relation); n != 0 {
			t.Errorf("intruder sees %d rows in %s", n, relation)
		}
	}
	for _, statement := range []string{"UPDATE balances SET posted = 999", "DELETE FROM outbox"} {
		tag, err := intruderTx.Exec(ctx, statement)
		if err != nil || tag.RowsAffected() != 0 {
			t.Errorf("%s: affected %d rows, err %v", statement, tag.RowsAffected(), err)
		}
	}
	_, err := intruderTx.Exec(ctx, "INSERT INTO ledgers (id, tenant_id, name) VALUES ($1, $2, 'forged')", ids.NewV7().String(), owner)
	assertDenied(t, err)
}

func TestNothingIsVisibleOrWritableWithoutTenant(t *testing.T) {
	cases := map[string]struct {
		db     database
		schema string
	}{
		"shared": {shared, tenantSchemaA},
		"single": {single, singleSchema},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			tenantID := seedTenant(t, tc.db, tc.schema)
			relations := listRelations(t, connect(t, tc.db.adminURL), tc.schema)

			tx := beginScoped(t, connect(t, tc.db.appURL), tc.schema, "")
			for _, relation := range relations {
				if n := countRows(t, tx, relation); n != 0 {
					t.Errorf("%d rows of %s visible without tenant", n, relation)
				}
			}
			_, err := tx.Exec(context.Background(), "INSERT INTO ledgers (id, tenant_id, name) VALUES ($1, $2, 'x')", ids.NewV7().String(), tenantID)
			assertDenied(t, err)
		})
	}
}

func TestReusedConnectionStaysClosedWithoutTenant(t *testing.T) {
	ctx := context.Background()
	tenantID := seedTenant(t, single, singleSchema)
	conn := connect(t, single.appURL)
	first := beginScoped(t, conn, singleSchema, tenantID)
	if err := first.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	for _, relation := range []string{"kura_catalog.ledgers", "kura_ledger.balances", "kura_read.balances"} {
		var n int
		if err := conn.QueryRow(ctx, "SELECT count(*) FROM "+relation).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s after the scoped transaction ended: %d rows, err %v", relation, n, err)
		}
	}
}

// TestQueryWithoutTenantFilterSeesOnlyItsTenant is the SaaS case: two tenants in the same schema, a query with
// no WHERE tenant_id, through the store every module uses, with the application and the jobs roles.
func TestQueryWithoutTenantFilterSeesOnlyItsTenant(t *testing.T) {
	ctx := context.Background()
	first := seedTenant(t, shared, tenantSchemaA)
	second := seedTenant(t, shared, tenantSchemaA)
	for role, databaseURL := range map[string]string{"app": shared.appURL, "jobs": shared.jobsURL} {
		t.Run(role, func(t *testing.T) {
			pool, err := pgxpool.New(ctx, databaseURL)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(pool.Close)
			db := pgstore.NewDB(pool, pgstore.WithSchemaSuffixes("ledger", "catalog", "holders"))
			for _, tenantID := range []string{first, second} {
				id, err := ids.Parse(tenantID)
				if err != nil {
					t.Fatal(err)
				}
				scoped := tenancy.WithTenant(ctx, tenancy.Tenant{ID: id, Resources: tenancy.Resources{Schema: tenantSchemaA}})
				err = db.InTx(scoped, func(ctx context.Context, tx pgx.Tx) error {
					for _, table := range []string{"ledgers", "accounts", "balances", "transactions", "entries", "holds", "outbox"} {
						rows, err := tx.Query(ctx, "SELECT DISTINCT tenant_id::text FROM "+table)
						if err != nil {
							return err
						}
						seen, err := pgx.CollectRows(rows, pgx.RowTo[string])
						if err != nil {
							return err
						}
						if !slices.Equal(seen, []string{tenantID}) {
							t.Errorf("%s as %s: tenants %v", table, tenantID, seen)
						}
					}
					return nil
				}, pgstore.WithReadOnly())
				if err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestJobsRoleSeesNothingWithoutTenant(t *testing.T) {
	seedTenant(t, shared, tenantSchemaA)
	tx := beginScoped(t, connect(t, shared.jobsURL), tenantSchemaA, "")
	for _, relation := range listRelations(t, connect(t, shared.adminURL), tenantSchemaA) {
		if n := countRows(t, tx, relation); n != 0 {
			t.Errorf("jobs role sees %d rows of %s without tenant", n, relation)
		}
	}
}
