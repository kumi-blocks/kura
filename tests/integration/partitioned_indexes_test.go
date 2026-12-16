//go:build integration

package integration

import (
	"context"
	"database/sql"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/kumi-blocks/libs/kumi-testkit/go/tenanttest"

	"github.com/kumi-blocks/kura/internal/ledger/closing"
	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
	"github.com/kumi-blocks/kura/internal/platform/migrate"
)

const partitionedIndexState = `
	SELECT p.relname || ':' || i.relname || ':' || am.amname || ':' || x.indisunique || ':' || x.indisvalid || ':' ||
	       pg_get_indexdef(x.indexrelid, 1, true) || ':' ||
	       ((SELECT count(*) FROM pg_inherits WHERE inhparent = p.oid) =
	        (SELECT count(*) FROM pg_inherits WHERE inhparent = i.oid))
	FROM pg_index x
	JOIN pg_class i ON i.oid = x.indexrelid
	JOIN pg_class p ON p.oid = x.indrelid
	JOIN pg_am am ON am.oid = i.relam
	WHERE p.relnamespace = $1::regnamespace AND p.relkind = 'p'
	  AND i.relname IN ('entries_tenant_transaction_seq_idx', 'operations_tenant_balance_version_idx',
	                    'transactions_created_at_brin_idx', 'entries_created_at_brin_idx', 'operations_created_at_brin_idx')
	ORDER BY 1`

func TestPartitionedTablesHaveTenantUniquesAndCreatedAtBrin(t *testing.T) {
	conn := connect(t, shared.adminURL)
	for _, base := range []string{tenantSchemaA, tenantSchemaB} {
		schema := migrate.BuildSchemaName(base, "ledger")
		want := []string{
			"entries:entries_created_at_brin_idx:brin:false:true:created_at:true",
			"entries:entries_tenant_transaction_seq_idx:btree:true:true:tenant_id:true",
			"operations:operations_created_at_brin_idx:brin:false:true:created_at:true",
			"operations:operations_tenant_balance_version_idx:btree:true:true:tenant_id:true",
			"transactions:transactions_created_at_brin_idx:brin:false:true:created_at:true",
		}
		if got := queryStrings(t, conn, partitionedIndexState, schema); !slices.Equal(got, want) {
			t.Errorf("%s: want indexes\n%v\ngot\n%v", schema, want, got)
		}
		columns := queryStrings(t, conn, `
			SELECT i.relname || ':' || string_agg(a.attname, ',' ORDER BY k.n)
			FROM pg_index x
			JOIN pg_class i ON i.oid = x.indexrelid
			CROSS JOIN LATERAL unnest(x.indkey) WITH ORDINALITY AS k (attnum, n)
			JOIN pg_attribute a ON a.attrelid = x.indrelid AND a.attnum = k.attnum
			WHERE i.relnamespace = $1::regnamespace AND i.relname IN ('entries_tenant_transaction_seq_idx', 'operations_tenant_balance_version_idx')
			GROUP BY i.relname ORDER BY 1`, schema)
		if want := []string{
			"entries_tenant_transaction_seq_idx:tenant_id,transaction_id,seq,created_at",
			"operations_tenant_balance_version_idx:tenant_id,account_id,asset_code,balance_key,balance_version,created_at",
		}; !slices.Equal(columns, want) {
			t.Errorf("%s: want unique columns %v, got %v", schema, want, columns)
		}
		if got := queryStrings(t, conn, `
			SELECT i.relname::text FROM pg_class i JOIN pg_am am ON am.oid = i.relam
			WHERE i.relnamespace = $1::regnamespace AND am.amname = 'brin'
			  AND NOT i.reloptions @> ARRAY['pages_per_range=32', 'autosummarize=on']`, schema); len(got) != 0 {
			t.Errorf("%s: want every created_at BRIN autosummarized with 32 pages per range, got %v", schema, got)
		}
		if got := queryStrings(t, conn, `
			SELECT conname::text FROM pg_constraint
			WHERE connamespace = $1::regnamespace AND contype = 'u' AND conrelid IN ($2::regclass, $3::regclass)`,
			schema, schema+".entries", schema+".operations"); len(got) != 0 {
			t.Errorf("%s: want the uniques without tenant dropped, got %v", schema, got)
		}
	}
}

func TestPartitionedIndexBuildResumesAfterAFailedPartition(t *testing.T) {
	ctx := context.Background()
	server, err := postgresServer.CreateDatabase(ctx, "kura_partitioned_index")
	if err != nil {
		t.Fatal(err)
	}
	if err = server.Exec(ctx,
		"CREATE SCHEMA scratch",
		"CREATE TABLE scratch.t (tenant_id uuid NOT NULL, k bigint NOT NULL, created_at timestamptz NOT NULL) PARTITION BY RANGE (created_at)",
		"CREATE TABLE scratch.t_default PARTITION OF scratch.t DEFAULT",
		"CREATE TABLE scratch.t_y2027m01 PARTITION OF scratch.t FOR VALUES FROM ('2027-01-01 00:00Z') TO ('2027-02-01 00:00Z')",
		"CREATE TABLE scratch.t_y2027m02 PARTITION OF scratch.t FOR VALUES FROM ('2027-02-01 00:00Z') TO ('2027-03-01 00:00Z')",
		"INSERT INTO scratch.t VALUES ('00000000-0000-0000-0000-000000000001', 1, '2027-01-10 00:00Z'), ('00000000-0000-0000-0000-000000000001', 1, '2027-01-10 00:00Z')",
		"CREATE UNIQUE INDEX t_y2027m02_tenant_k_idx ON scratch.t_y2027m02 (tenant_id, k, created_at)",
	); err != nil {
		t.Fatal(err)
	}
	config, err := pgx.ParseConfig(server.AdminURL)
	if err != nil {
		t.Fatal(err)
	}
	config.RuntimeParams["search_path"] = "scratch"
	db := stdlib.OpenDB(*config)
	t.Cleanup(func() { _ = db.Close() })
	idx := migrate.PartitionedIndex{Table: "t", Name: "t_tenant_k_idx", Unique: true, Columns: []string{"tenant_id", "k", "created_at"}}

	if err = idx.Build(ctx, db); err == nil {
		t.Fatal("want the build to fail on the duplicated rows")
	}
	if got := readScratchIndexes(t, db); !slices.Equal(got, []string{
		"t_default_tenant_k_idx:true:true:", "t_tenant_k_idx:false:false:", "t_y2027m01_tenant_k_idx:false:false:", "t_y2027m02_tenant_k_idx:true:false:",
	}) {
		t.Fatalf("want the parent invalid and the failed partition left with an invalid index, got %v", got)
	}

	if _, err = db.ExecContext(ctx, "DELETE FROM t_y2027m01 WHERE ctid = (SELECT max(ctid) FROM t_y2027m01)"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = idx.Build(ctx, db); err != nil {
			t.Fatalf("want the build to resume, got %v", err)
		}
	}
	brin := migrate.PartitionedIndex{Table: "t", Name: "t_created_at_brin_idx", Method: "brin", Columns: []string{"created_at"}, With: "pages_per_range = 32"}
	if err = brin.Build(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, "CREATE TABLE t_y2027m03 PARTITION OF t FOR VALUES FROM ('2027-03-01 00:00Z') TO ('2027-04-01 00:00Z')"); err != nil {
		t.Fatal(err)
	}
	if got := readScratchIndexes(t, db); !slices.Equal(got, []string{
		"t_created_at_brin_idx:true:false:{pages_per_range=32}",
		"t_default_created_at_brin_idx:true:true:{pages_per_range=32}", "t_default_tenant_k_idx:true:true:",
		"t_tenant_k_idx:true:false:", "t_y2027m01_created_at_brin_idx:true:true:{pages_per_range=32}", "t_y2027m01_tenant_k_idx:true:true:",
		"t_y2027m02_created_at_brin_idx:true:true:{pages_per_range=32}", "t_y2027m02_tenant_k_idx:true:true:",
		"t_y2027m03_created_at_idx:true:true:{pages_per_range=32}", "t_y2027m03_tenant_id_k_created_at_idx:true:true:",
	}) {
		t.Fatalf("want every partition indexed and attached, a new one included with the same storage, got %v", got)
	}
	_, err = db.ExecContext(ctx, "INSERT INTO t VALUES ('00000000-0000-0000-0000-000000000001', 1, '2027-01-10 00:00Z')")
	if err == nil {
		t.Error("want the unique enforced through the parent")
	}
}

func readScratchIndexes(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), `
		SELECT i.relname || ':' || x.indisvalid || ':' || i.relispartition || ':' || coalesce(i.reloptions::text, '')
		FROM pg_index x JOIN pg_class i ON i.oid = x.indexrelid
		WHERE i.relnamespace = 'scratch'::regnamespace
		ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		got = append(got, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestDailyCloseReadsTheDayThroughTheCreatedAtBrin(t *testing.T) {
	ctx := context.Background()
	tenants, err := tenanttest.NewSingle(singleSchema)
	if err != nil {
		t.Fatal(err)
	}
	db, err := createMigratedDatabase(ctx, "kura_daily_close_brin", tenants)
	if err != nil {
		t.Fatal(err)
	}
	tenant := tenants.ListTenants()[0]
	ledger := ids.NewV7()
	seedMonthOfMovement(t, db.adminURL, tenant.ID, ledger)

	pool, err := pgxpool.New(ctx, db.appURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	store := bootstrap.NewDailyCloseStore(postgres.NewDB(pool, postgres.WithSchemaSuffixes("ledger", "catalog")), time.Minute)
	startsAt := time.Date(2027, time.January, 15, 0, 0, 0, 0, time.UTC)
	var activity closing.Activity
	err = store.RunInTx(tenancy.WithTenant(ctx, tenant), func(ctx context.Context, tx closing.Tx) error {
		activity, err = tx.ReadActivity(ctx, ledger, startsAt, startsAt.Add(24*time.Hour))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if activity.TransactionsCount == 0 || len(activity.Operations) == 0 {
		t.Fatalf("want the day's movement read, got %d transactions and %d operations", activity.TransactionsCount, len(activity.Operations))
	}
	pool.Reset()

	admin := connect(t, db.adminURL)
	deadline := time.Now().Add(15 * time.Second)
	for {
		used := queryStrings(t, admin, `
			SELECT indexrelname::text FROM pg_stat_user_indexes
			WHERE schemaname = $1 AND indexrelname LIKE '%y2027m01_created_at_brin_idx' AND idx_scan > 0
			ORDER BY 1`, migrate.BuildSchemaName(singleSchema, "ledger"))
		if slices.Contains(used, "transactions_y2027m01_created_at_brin_idx") {
			t.Logf("created_at BRIN indexes scanned by the daily close: %v", used)
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("want the daily close to read transactions through the created_at BRIN, scanned %v", used)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// seedMonthOfMovement writes January 2027 in created_at order, one transaction every 30 seconds spread over four
// ledgers, with two entries and two operations each on two accounts, then vacuums, as autovacuum would, so the
// BRIN ranges get summarized. Foreign keys are skipped, so the ledgers
// need no catalog rows.
func seedMonthOfMovement(t *testing.T, adminURL string, tenantID, ledger ids.UUID) {
	t.Helper()
	conn := connect(t, adminURL)
	ctx := context.Background()
	schema := migrate.BuildSchemaName(singleSchema, "ledger")
	for _, step := range []struct {
		sql  string
		args []any
	}{
		{sql: "SET session_replication_role = replica"},
		{sql: "SET search_path = " + pgx.Identifier{schema}.Sanitize()},
		{args: []any{tenantID, ledger}, sql: `INSERT INTO ` + pgx.Identifier{migrate.BuildSchemaName(singleSchema, "catalog"), "accounts"}.Sanitize() + ` (id, tenant_id, ledger_id, alias)
		 SELECT ('00000000-0000-0000-0000-00000000000' || s)::uuid, $1, $2, 'account-' || s FROM generate_series(0, 1) AS s`},
		{args: []any{tenantID, ledger}, sql: `INSERT INTO transactions (id, created_at, tenant_id, ledger_id, type)
		 SELECT gen_random_uuid(), timestamptz '2027-01-01 00:00Z' + g * interval '30 seconds', $1,
		        CASE WHEN g % 4 = 0 THEN $2::uuid ELSE gen_random_uuid() END, 'posting'
		 FROM generate_series(0, 89279) AS g`},
		{sql: `INSERT INTO entries (id, created_at, tenant_id, transaction_id, seq, account_id, asset_code, balance_key, direction, amount)
		 SELECT gen_random_uuid(), t.created_at, t.tenant_id, t.id, s, ('00000000-0000-0000-0000-00000000000' || s)::uuid, 'BRL', 'default',
		        CASE WHEN s = 0 THEN 'debit' ELSE 'credit' END, 100
		 FROM transactions t CROSS JOIN generate_series(0, 1) AS s
		 ORDER BY t.created_at, s`},
		{sql: `INSERT INTO operations (id, created_at, tenant_id, transaction_id, entry_id, account_id, asset_code, balance_key,
		        posted_before, posted_after, on_hold_before, on_hold_after, balance_version)
		 SELECT gen_random_uuid(), e.created_at, e.tenant_id, e.transaction_id, e.id, e.account_id, e.asset_code, e.balance_key,
		        0, 0, 0, 0, row_number() OVER (PARTITION BY e.account_id ORDER BY e.created_at)
		 FROM entries e
		 ORDER BY e.created_at, e.seq`},
		{sql: "VACUUM (ANALYZE) transactions, entries, operations"},
	} {
		if _, err := conn.Exec(ctx, step.sql, step.args...); err != nil {
			t.Fatalf("%s: %v", step.sql, err)
		}
	}
}
