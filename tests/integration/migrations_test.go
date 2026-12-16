//go:build integration

package integration

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"

	"github.com/kumi-blocks/kura/internal/platform/migrate"
	"github.com/kumi-blocks/kura/migrations"
)

var groupTables = map[string][]string{
	"holders": {"holders"},
	"catalog": {"accounting_routes", "accounts", "assets", "balance_keys", "ledgers"},
	"ledger": {
		"balances", "entries", "holds", "idempotency_keys", "operations", "outbox",
		"transaction_external_ids", "transactions",
	},
}

const schemaFingerprint = `
	SELECT n.nspname || '.' || c.relname || ':' || c.relkind::text || ':' || c.relrowsecurity || c.relforcerowsecurity
	FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
	WHERE n.nspname ~ '_(holders|catalog|ledger|read)$'
	UNION ALL
	SELECT table_schema || '.' || table_name || '.' || column_name || ':' || data_type || ':' || is_nullable || ':' || coalesce(column_default, '')
	FROM information_schema.columns WHERE table_schema ~ '_(holders|catalog|ledger|read)$'
	UNION ALL
	SELECT connamespace::regnamespace::text || '.' || conname || ':' || pg_get_constraintdef(oid)
	FROM pg_constraint WHERE connamespace::regnamespace::text ~ '_(holders|catalog|ledger|read)$'
	UNION ALL
	SELECT schemaname || '.' || tablename || '.' || policyname || ':' || coalesce(qual, '') || ':' || coalesce(with_check, '')
	FROM pg_policies WHERE schemaname ~ '_(holders|catalog|ledger|read)$'
	UNION ALL
	SELECT table_schema || '.' || table_name || ':' || grantee || ':' || privilege_type
	FROM information_schema.role_table_grants WHERE table_schema ~ '_(holders|catalog|ledger|read)$'
	ORDER BY 1`

func TestSharedModeMigratesEveryTenantSchema(t *testing.T) {
	conn := connect(t, shared.adminURL)
	for _, base := range []string{tenantSchemaA, tenantSchemaB} {
		assertMigrated(t, conn, base)
	}
	want := []string{"tenant_a_catalog", "tenant_a_holders", "tenant_a_ledger", "tenant_a_read", "tenant_b_catalog", "tenant_b_holders", "tenant_b_ledger", "tenant_b_read"}
	if got := listTableSchemas(t, conn); !slices.Equal(got, want) {
		t.Errorf("want tables only in %v, got %v", want, got)
	}
}

func TestSingleModeMigratesOnce(t *testing.T) {
	conn := connect(t, single.adminURL)
	assertMigrated(t, conn, singleSchema)
	want := []string{"kura_catalog", "kura_holders", "kura_ledger", "kura_read"}
	if got := listTableSchemas(t, conn); !slices.Equal(got, want) {
		t.Errorf("want tables only in %v, got %v", want, got)
	}
}

func TestEachSchemaKeepsItsOwnVersionTable(t *testing.T) {
	conn := connect(t, shared.adminURL)
	got := queryStrings(t, conn, `SELECT schemaname::text FROM pg_tables WHERE tablename = $1 ORDER BY 1`, migrate.VersionTable)
	want := []string{"tenant_a_catalog", "tenant_a_holders", "tenant_a_ledger", "tenant_a_read", "tenant_b_catalog", "tenant_b_holders", "tenant_b_ledger", "tenant_b_read"}
	if !slices.Equal(got, want) {
		t.Errorf("want %s in %v, got %v", migrate.VersionTable, want, got)
	}
	versions := queryStrings(t, conn, `SELECT version_id::text FROM tenant_b_ledger.goose_db_version WHERE version_id > 0 ORDER BY version_id::bigint`)
	if want := listVersions(t, "ledger"); !slices.Equal(versions, want) {
		t.Errorf("want ledger versions %v, got %v", want, versions)
	}
}

func TestForeignKeysStayInsideTheTenant(t *testing.T) {
	conn := connect(t, shared.adminURL)
	crossing := queryStrings(t, conn, `
		SELECT DISTINCT c.conrelid::regclass::text || ' -> ' || c.confrelid::regclass::text
		FROM pg_constraint c
		JOIN pg_class f ON f.oid = c.conrelid
		JOIN pg_class t ON t.oid = c.confrelid
		WHERE c.contype = 'f'
		  AND regexp_replace(f.relnamespace::regnamespace::text, '_(holders|catalog|ledger|read)$', '')
		   <> regexp_replace(t.relnamespace::regnamespace::text, '_(holders|catalog|ledger|read)$', '')`)
	if len(crossing) != 0 {
		t.Errorf("foreign keys cross tenants: %v", crossing)
	}
	toHolders := queryStrings(t, conn, `
		SELECT DISTINCT c.conname::text FROM pg_constraint c
		JOIN pg_class t ON t.oid = c.confrelid
		WHERE c.contype = 'f' AND c.connamespace = 'tenant_b_catalog'::regnamespace
		  AND t.relnamespace = 'tenant_b_holders'::regnamespace`)
	if !slices.Equal(toHolders, []string{"accounts_holder_fk"}) {
		t.Errorf("want accounts_holder_fk from the catalog schema to the holders schema, got %v", toHolders)
	}
	toCatalog := queryStrings(t, conn, `
		SELECT DISTINCT c.conname::text FROM pg_constraint c
		JOIN pg_class t ON t.oid = c.confrelid
		WHERE c.contype = 'f' AND c.connamespace = 'tenant_b_ledger'::regnamespace
		  AND t.relnamespace = 'tenant_b_catalog'::regnamespace`)
	if len(toCatalog) == 0 {
		t.Error("want foreign keys from the ledger schema to the catalog schema")
	}
}

func TestApplyingTwiceChangesNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		db      database
		schemas []string
	}{
		"shared": {shared, []string{tenantSchemaA, tenantSchemaB}},
		"single": {single, []string{singleSchema}},
	} {
		t.Run(name, func(t *testing.T) {
			conn := connect(t, tc.db.adminURL)
			revisions := buildRevisionsQuery(tc.schemas)
			beforeRevisions, beforeSchema := queryStrings(t, conn, revisions), queryStrings(t, conn, schemaFingerprint)
			if err := applyMigrations(context.Background(), tc.db.adminURL, tc.schemas); err != nil {
				t.Fatal(err)
			}
			if after := queryStrings(t, conn, revisions); !slices.Equal(beforeRevisions, after) {
				t.Errorf("revisions changed from %v to %v", beforeRevisions, after)
			}
			if after := queryStrings(t, conn, schemaFingerprint); !slices.Equal(beforeSchema, after) {
				t.Errorf("schema changed on the second run: %d entries before, %d after", len(beforeSchema), len(after))
			}
		})
	}
}

func TestStatusReportsEveryMigrationApplied(t *testing.T) {
	migrator, err := newMigrator(shared.adminURL, appUser, []string{tenantSchemaA, tenantSchemaB})
	if err != nil {
		t.Fatal(err)
	}
	statuses, err := migrator.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := 2 * (len(listVersions(t, "holders")) + len(listVersions(t, "catalog")) + len(listVersions(t, "ledger")) + len(listVersions(t, "read")))
	if len(statuses) != want {
		t.Fatalf("want %d statuses, got %d", want, len(statuses))
	}
	for _, s := range statuses {
		if !s.Applied || s.AppliedAt.IsZero() {
			t.Errorf("want %s %s applied, got %+v", s.Schema, s.Name, s)
		}
	}
}

func TestStatusOfAnUnknownTenantChangesNothing(t *testing.T) {
	migrator, err := newMigrator(shared.adminURL, appUser, []string{"tenant_new"})
	if err != nil {
		t.Fatal(err)
	}
	statuses, err := migrator.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(statuses) == 0 || slices.ContainsFunc(statuses, func(s migrate.MigrationStatus) bool { return s.Applied }) {
		t.Errorf("want every migration pending, got %+v", statuses)
	}
	conn := connect(t, shared.adminURL)
	if got := queryStrings(t, conn, `SELECT nspname::text FROM pg_namespace WHERE nspname LIKE 'tenant_new%'`); len(got) != 0 {
		t.Errorf("status created schemas %v", got)
	}
}

func TestMigrationStopsAtTheFirstError(t *testing.T) {
	adminURL := createEmptyDatabase(t, "kura_broken")
	source := fstest.MapFS{
		"holders/00001_holders.sql": {Data: []byte("-- +goose Up\nCREATE TABLE holders (id uuid PRIMARY KEY);\n")},
		"catalog/00001_catalog.sql": {Data: []byte("-- +goose Up\nCREATE TABLE ledgers (id uuid PRIMARY KEY);\n")},
		"catalog/00002_broken.sql":  {Data: []byte("-- +goose Up\nALTER TABLE missing ADD COLUMN x text;\n")},
		"ledger/00001_ledger.sql":   {Data: []byte("-- +goose Up\nCREATE TABLE balances (id uuid PRIMARY KEY);\n")},
	}
	migrator, err := migrate.New(slog.New(slog.DiscardHandler), migrate.Options{
		DatabaseURL: adminURL,
		AppRole:     appUser,
		Source:      source,
		BaseSchemas: []string{"broken_a", "broken_b"},
	})
	if err != nil {
		t.Fatal(err)
	}
	err = migrator.Up(context.Background())
	if err == nil || !strings.Contains(err.Error(), "broken_a_catalog") {
		t.Fatalf("want the failure reported on broken_a_catalog, got %v", err)
	}
	conn := connect(t, adminURL)
	if got := queryStrings(t, conn, `SELECT nspname::text FROM pg_namespace WHERE nspname LIKE 'broken_%' ORDER BY 1`); !slices.Equal(got, []string{"broken_a_catalog", "broken_a_holders"}) {
		t.Errorf("want only broken_a_holders and broken_a_catalog created before the stop, got %v", got)
	}
	if got := queryStrings(t, conn, `SELECT version_id::text FROM broken_a_catalog.goose_db_version WHERE version_id > 0`); !slices.Equal(got, []string{"1"}) {
		t.Errorf("want only version 1 recorded, got %v", got)
	}
}

func TestApplicationRoleCannotReadMigrationHistory(t *testing.T) {
	conn := connect(t, shared.appURL)
	for _, schema := range []string{"tenant_a_holders", "tenant_a_catalog", "tenant_a_ledger"} {
		_, err := conn.Exec(context.Background(), "SELECT 1 FROM "+schema+"."+migrate.VersionTable)
		assertDenied(t, err)
	}
}

func TestGrantingARoleThatIgnoresRLSIsRefused(t *testing.T) {
	admin := connect(t, shared.adminURL)
	migrator, err := newMigrator(shared.adminURL, admin.Config().User, []string{tenantSchemaA})
	if err != nil {
		t.Fatal(err)
	}
	if err := migrator.Up(context.Background()); err == nil || !strings.Contains(err.Error(), "BYPASSRLS") {
		t.Errorf("want the superuser refused, got %v", err)
	}
}

func TestJobsRoleThatIgnoresRLSIsRefused(t *testing.T) {
	admin := connect(t, shared.adminURL)
	migrator, err := migrate.New(slog.New(slog.DiscardHandler), migrate.Options{
		DatabaseURL: shared.adminURL, AppRole: appUser, JobsRole: admin.Config().User, Source: migrations.FS, BaseSchemas: []string{tenantSchemaA},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := migrator.Up(context.Background()); err == nil || !strings.Contains(err.Error(), "jobs role") {
		t.Errorf("want the superuser refused as jobs role, got %v", err)
	}
}

func TestRoleThatInheritsTheTableOwnerIsRefused(t *testing.T) {
	ctx := context.Background()
	admin := connect(t, shared.adminURL)
	const heir = "kura_owner_heir"
	if _, err := admin.Exec(ctx, "CREATE ROLE "+heir+" NOSUPERUSER NOBYPASSRLS IN ROLE "+pgx.Identifier{admin.Config().User}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(context.Background(), "DROP ROLE "+heir) })
	migrator, err := newMigrator(shared.adminURL, heir, []string{tenantSchemaA})
	if err != nil {
		t.Fatal(err)
	}
	if err := migrator.Up(ctx); err == nil || !strings.Contains(err.Error(), "owns the tables") {
		t.Errorf("want a role that inherits the owner refused, got %v", err)
	}
}

func buildRevisionsQuery(bases []string) string {
	parts := make([]string, 0, len(bases)*len(migrate.Groups))
	for _, base := range bases {
		for _, group := range migrate.Groups {
			schema := pgx.Identifier{migrate.BuildSchemaName(base, group), migrate.VersionTable}.Sanitize()
			parts = append(parts, "SELECT '"+base+"_"+group+":' || version_id || ':' || is_applied || ':' || tstamp FROM "+schema)
		}
	}
	return strings.Join(parts, " UNION ALL ") + " ORDER BY 1"
}

func listVersions(t *testing.T, group string) []string {
	t.Helper()
	files, err := migrations.FS.ReadDir(group)
	if err != nil {
		t.Fatal(err)
	}
	versions := make([]string, 0, len(files))
	for _, f := range files {
		version, _, _ := strings.Cut(f.Name(), "_")
		versions = append(versions, strings.TrimLeft(version, "0"))
	}
	for _, m := range migrations.Go[group] {
		versions = append(versions, strconv.FormatInt(m.Version, 10))
	}
	slices.SortFunc(versions, func(a, b string) int {
		x, _ := strconv.ParseInt(a, 10, 64)
		y, _ := strconv.ParseInt(b, 10, 64)
		return cmp.Compare(x, y)
	})
	return versions
}

func createEmptyDatabase(t *testing.T, name string) string {
	t.Helper()
	db, err := postgresServer.CreateDatabase(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	return db.AdminURL
}

func TestEnsureDatabaseCreatesItOnce(t *testing.T) {
	ctx := context.Background()
	config, err := pgx.ParseConfig(shared.adminURL)
	if err != nil {
		t.Fatal(err)
	}
	url := strings.Replace(shared.adminURL, "/"+config.Database+"?", "/kura_ensure_test?", 1)
	if url == shared.adminURL {
		url = strings.Replace(shared.adminURL, "/"+config.Database, "/kura_ensure_test", 1)
	}
	created, err := migrate.EnsureDatabase(ctx, url)
	if err != nil || !created {
		t.Fatalf("first call: created=%v err=%v", created, err)
	}
	created, err = migrate.EnsureDatabase(ctx, url)
	if err != nil || created {
		t.Fatalf("second call: created=%v err=%v", created, err)
	}
	conn := connect(t, url)
	var name string
	if err := conn.QueryRow(ctx, "SELECT current_database()").Scan(&name); err != nil || name != "kura_ensure_test" {
		t.Fatalf("connected to %q, err %v", name, err)
	}
}
