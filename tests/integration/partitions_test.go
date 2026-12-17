//go:build integration

package integration

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/kumi-blocks/libs/kumi-testkit/go/tenanttest"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/kumi-blocks/kura/internal/platform/migrate"
	"github.com/kumi-blocks/kura/internal/platform/partition"
)

var (
	partitionedTables  = []string{"entries", "operations", "transactions"}
	partitionsNow      = time.Date(2027, time.November, 15, 12, 0, 0, 0, time.UTC)
	newPartitionMonths = []string{"_y2028m01", "_y2028m02", "_y2028m03", "_y2028m04", "_y2028m05"}

	partitionDBsOnce sync.Once
	partitionDBs     map[string]partitionDB
	partitionDBsErr  error
)

type partitionDB struct {
	database
	bases   []string
	tenants []tenancy.Tenant
}

// preparePartitionDBs migrates databases of their own, so the partitions created here do not leak into other tests.
func preparePartitionDBs(t *testing.T) map[string]partitionDB {
	t.Helper()
	partitionDBsOnce.Do(func() {
		single, err := tenanttest.NewSingle(singleSchema)
		if err != nil {
			partitionDBsErr = err
			return
		}
		partitionDBs = map[string]partitionDB{}
		for mode, tenants := range map[string]*tenanttest.Fixture{"shared": sharedTenants, "single": single} {
			db, err := createMigratedDatabase(context.Background(), "kura_partitions_"+mode, tenants)
			if err != nil {
				partitionDBsErr = err
				return
			}
			partitionDBs[mode] = partitionDB{database: db, bases: tenants.ListSchemas(), tenants: tenants.ListTenants()}
		}
	})
	if partitionDBsErr != nil {
		t.Fatal(partitionDBsErr)
	}
	return partitionDBs
}

func runMaintainer(t *testing.T, db partitionDB, horizon int) ([]partition.Result, map[string]map[string]int64, error) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	recorder, err := partition.NewMetricRecorder(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	if err != nil {
		t.Fatal(err)
	}
	maintainer, err := partition.New(slog.New(slog.DiscardHandler), partition.Options{
		DatabaseURL:   db.adminURL,
		Tenants:       db.tenants,
		HorizonMonths: horizon,
		Now:           func() time.Time { return partitionsNow },
		Recorder:      recorder,
	})
	if err != nil {
		t.Fatal(err)
	}
	results, err := maintainer.Ensure(context.Background())
	return results, readGauges(t, reader), err
}

func ensurePartitions(t *testing.T, db partitionDB, horizon int) ([]partition.Result, map[string]int64) {
	t.Helper()
	results, gauges, err := runMaintainer(t, db, horizon)
	if err != nil {
		t.Fatal(err)
	}
	if gauges["kura_partition_last_success_timestamp_seconds"][""] != partitionsNow.Unix() {
		t.Errorf("last success = %v, want %d", gauges["kura_partition_last_success_timestamp_seconds"], partitionsNow.Unix())
	}
	return results, gauges["kura_partition_horizon_months"]
}

// readGauges maps metric name to "schema.table" to value; a gauge without attributes is under "".
func readGauges(t *testing.T, reader *sdkmetric.ManualReader) map[string]map[string]int64 {
	t.Helper()
	var data metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &data); err != nil {
		t.Fatal(err)
	}
	gauges := map[string]map[string]int64{}
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			gauge, ok := m.Data.(metricdata.Gauge[int64])
			if !ok {
				continue
			}
			gauges[m.Name] = map[string]int64{}
			for _, point := range gauge.DataPoints {
				key := ""
				if schema, ok := point.Attributes.Value("schema"); ok {
					table, _ := point.Attributes.Value("table")
					key = schema.AsString() + "." + table.AsString()
				}
				gauges[m.Name][key] = point.Value
			}
		}
	}
	return gauges
}

func listLedgerSchemas(bases []string) []string {
	schemas := make([]string, 0, len(bases))
	for _, base := range bases {
		schemas = append(schemas, migrate.BuildSchemaName(base, "ledger"))
	}
	return schemas
}

func TestPartitionMaintainerKeepsTheHorizonInSharedAndSingle(t *testing.T) {
	for mode, db := range preparePartitionDBs(t) {
		t.Run(mode, func(t *testing.T) {
			results, horizons := ensurePartitions(t, db, 0)
			assertNothingCreated(t, results, 1)
			assertHorizonMetric(t, horizons, db.bases, 1)

			results, horizons = ensurePartitions(t, db, partition.DefaultHorizonMonths)
			assertCreatedNewMonths(t, results, len(db.bases))
			assertHorizonMetric(t, horizons, db.bases, partition.DefaultHorizonMonths)
			assertPartitionsMatchHorizon(t, db)

			results, horizons = ensurePartitions(t, db, partition.DefaultHorizonMonths)
			assertNothingCreated(t, results, partition.DefaultHorizonMonths)
			assertHorizonMetric(t, horizons, db.bases, partition.DefaultHorizonMonths)
			assertNewPartitionsProtected(t, db)
		})
	}
}

func assertNothingCreated(t *testing.T, results []partition.Result, horizon int) {
	t.Helper()
	for _, r := range results {
		if len(r.Created) != 0 || r.HorizonMonths != horizon {
			t.Errorf("%s.%s: created %v horizon %d, want nothing created and %d", r.Schema, r.Table, r.Created, r.HorizonMonths, horizon)
		}
	}
}

func assertCreatedNewMonths(t *testing.T, results []partition.Result, schemas int) {
	t.Helper()
	if want := schemas * len(partitionedTables); len(results) != want {
		t.Fatalf("got %d results, want %d: %+v", len(results), want, results)
	}
	for _, r := range results {
		want := make([]string, 0, len(newPartitionMonths))
		for _, suffix := range newPartitionMonths {
			want = append(want, r.Table+suffix)
		}
		if !slices.Equal(r.Created, want) || r.HorizonMonths != partition.DefaultHorizonMonths {
			t.Errorf("%s.%s: created %v horizon %d, want %v and %d", r.Schema, r.Table, r.Created, r.HorizonMonths, want, partition.DefaultHorizonMonths)
		}
	}
}

func assertHorizonMetric(t *testing.T, horizons map[string]int64, bases []string, want int64) {
	t.Helper()
	if len(horizons) != len(bases)*len(partitionedTables) {
		t.Errorf("metric has %d series, want %d: %v", len(horizons), len(bases)*len(partitionedTables), horizons)
	}
	for _, schema := range listLedgerSchemas(bases) {
		for _, table := range partitionedTables {
			if got := horizons[schema+"."+table]; got != want {
				t.Errorf("kura_partition_horizon_months{schema=%q,table=%q} = %d, want %d", schema, table, got, want)
			}
		}
	}
}

func assertPartitionsMatchHorizon(t *testing.T, db partitionDB) {
	t.Helper()
	conn := connect(t, db.adminURL)
	for _, schema := range listLedgerSchemas(db.bases) {
		for _, table := range partitionedTables {
			bounds := queryStrings(t, conn, `
				SELECT pg_get_expr(c.relpartbound, c.oid) FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
				WHERE i.inhparent = $1::regclass AND c.relname IN ($2, $3)
				ORDER BY c.relname`, schema+"."+table, table+"_y2028m05", table+"_y2028m06")
			want := []string{"FOR VALUES FROM ('2028-05-01 00:00:00+00') TO ('2028-06-01 00:00:00+00')"}
			if !slices.Equal(bounds, want) {
				t.Errorf("%s.%s: partitions for 2028-05/06 = %v, want only %v", schema, table, bounds, want)
			}
		}
	}
}

func assertNewPartitionsProtected(t *testing.T, db partitionDB) {
	t.Helper()
	conn := connect(t, db.adminURL)
	for _, schema := range listLedgerSchemas(db.bases) {
		unprotected := queryStrings(t, conn, `
			SELECT c.relname::text FROM pg_class c
			WHERE c.relnamespace = $1::regnamespace AND c.relname ~ '_y2028m0[1-5]$'
			  AND NOT (c.relrowsecurity AND c.relforcerowsecurity
			           AND EXISTS (SELECT 1 FROM pg_policy p WHERE p.polrelid = c.oid AND p.polname = c.relname || '_tenant')
			           AND has_table_privilege($2, c.oid, 'SELECT, INSERT, UPDATE, DELETE'))`, schema, appUser)
		if len(unprotected) != 0 {
			t.Errorf("%s: new partitions without forced RLS, tenant policy or grants: %v", schema, unprotected)
		}
	}
}

func TestTenantCannotSeeRowsOfAnotherInNewPartitions(t *testing.T) {
	ctx := context.Background()
	db := preparePartitionDBs(t)["shared"]
	ensurePartitions(t, db, partition.DefaultHorizonMonths)
	base := db.bases[0]
	owner, intruder := ids.NewV7().String(), ids.NewV7().String()
	for _, tenantID := range []string{owner, intruder} {
		tx := beginScoped(t, connect(t, db.appURL), base, tenantID)
		seed := strings.ReplaceAll(buildSeed(tenantID), "2026-12-13T12:00:00Z", "2028-03-10T12:00:00Z")
		if _, err := tx.Exec(ctx, seed); err != nil {
			t.Fatalf("seed %s: %v", tenantID, err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for _, tenantID := range []string{owner, intruder} {
		tx := beginScoped(t, connect(t, db.appURL), base, tenantID)
		for _, table := range partitionedTables {
			var total, own int
			err := tx.QueryRow(ctx, "SELECT count(*), count(*) FILTER (WHERE tenant_id = $1) FROM "+table+"_y2028m03", tenantID).Scan(&total, &own)
			if err != nil {
				t.Fatalf("read %s_y2028m03: %v", table, err)
			}
			if total != 1 || own != 1 {
				t.Errorf("tenant %s sees %d rows in %s_y2028m03 (%d its own), want only its own row", tenantID, total, table, own)
			}
		}
	}
	tx := beginScoped(t, connect(t, db.appURL), base, "")
	if n := countRows(t, tx, "transactions_y2028m03"); n != 0 {
		t.Errorf("without a tenant %d rows are visible in transactions_y2028m03", n)
	}
}

// The SQL below is the runbook of the core-kura README for rows that landed in DEFAULT.
const (
	runbookMoveOut = `
		CREATE SCHEMA kura_maintenance;
		CREATE TABLE kura_maintenance.transactions AS SELECT * FROM {schema}.transactions_default WHERE created_at >= '{from}' AND created_at < '{to}';
		CREATE TABLE kura_maintenance.entries AS SELECT * FROM {schema}.entries_default WHERE created_at >= '{from}' AND created_at < '{to}';
		CREATE TABLE kura_maintenance.operations AS SELECT * FROM {schema}.operations_default WHERE created_at >= '{from}' AND created_at < '{to}';
		DELETE FROM {schema}.operations_default WHERE created_at >= '{from}' AND created_at < '{to}';
		DELETE FROM {schema}.entries_default WHERE created_at >= '{from}' AND created_at < '{to}';
		DELETE FROM {schema}.transactions_default WHERE created_at >= '{from}' AND created_at < '{to}';`
	runbookMoveBack = `
		INSERT INTO {schema}.transactions SELECT * FROM kura_maintenance.transactions;
		INSERT INTO {schema}.entries SELECT * FROM kura_maintenance.entries;
		INSERT INTO {schema}.operations SELECT * FROM kura_maintenance.operations;
		DROP SCHEMA kura_maintenance CASCADE;`
)

func runRunbookStep(t *testing.T, adminURL, step, schema string) {
	t.Helper()
	ctx := context.Background()
	sql := strings.NewReplacer("{schema}", schema, "{from}", "2028-02-01 00:00:00+00", "{to}", "2028-03-01 00:00:00+00").Replace(step)
	err := pgx.BeginFunc(ctx, connect(t, adminURL), func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, sql)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRowsInDefaultBlockTheirMonthUntilMovedOut(t *testing.T) {
	db := prepareBlockedDB(t)
	tenantID := db.tenants[0].ID.String()
	seedMonth(t, db, tenantID, "2028-02-10T12:00:00Z")

	results, gauges, err := runMaintainer(t, db, partition.DefaultHorizonMonths)
	if err == nil || !strings.Contains(err.Error(), "block partitions") {
		t.Errorf("want an error naming the blocked partitions, got %v", err)
	}
	assertBlockedByDefault(t, results, gauges)

	runRunbookStep(t, db.adminURL, runbookMoveOut, "blocked_ledger")
	results, _ = ensurePartitions(t, db, partition.DefaultHorizonMonths)
	runRunbookStep(t, db.adminURL, runbookMoveBack, "blocked_ledger")
	for _, r := range results {
		if !slices.Equal(r.Created, []string{r.Table + "_y2028m02"}) || r.HorizonMonths != partition.DefaultHorizonMonths || r.DefaultRows != 0 {
			t.Errorf("%s.%s after the runbook: %+v, want 2028-02 created, full horizon and DEFAULT empty", r.Schema, r.Table, r)
		}
	}
	owner := beginScoped(t, connect(t, db.appURL), "blocked", tenantID)
	for _, table := range partitionedTables {
		if n := countRows(t, owner, table+"_y2028m02"); n != 1 {
			t.Errorf("%s_y2028m02 has %d rows after the runbook, want 1", table, n)
		}
	}
}

func prepareBlockedDB(t *testing.T) partitionDB {
	t.Helper()
	tenants, err := tenanttest.NewSingle("blocked")
	if err != nil {
		t.Fatal(err)
	}
	migrated, err := createMigratedDatabase(context.Background(), "kura_partitions_blocked", tenants)
	if err != nil {
		t.Fatal(err)
	}
	return partitionDB{database: migrated, bases: tenants.ListSchemas(), tenants: tenants.ListTenants()}
}

func seedMonth(t *testing.T, db partitionDB, tenantID, at string) {
	t.Helper()
	ctx := context.Background()
	tx := beginScoped(t, connect(t, db.appURL), db.bases[0], tenantID)
	if _, err := tx.Exec(ctx, strings.ReplaceAll(buildSeed(tenantID), "2026-12-13T12:00:00Z", at)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

func assertBlockedByDefault(t *testing.T, results []partition.Result, gauges map[string]map[string]int64) {
	t.Helper()
	for _, r := range results {
		if !slices.Equal(r.Blocked, []string{r.Table + "_y2028m02"}) || r.HorizonMonths != 2 || r.DefaultRows != 1 || len(r.Created) != 4 {
			t.Errorf("%s.%s: %+v, want 2028-02 blocked, horizon 2, 1 default row and the 4 other months created", r.Schema, r.Table, r)
		}
		if got := gauges["kura_partition_default_rows"][r.Schema+"."+r.Table]; got != 1 {
			t.Errorf("kura_partition_default_rows{%s.%s} = %d, want 1", r.Schema, r.Table, got)
		}
	}
	if _, ok := gauges["kura_partition_last_success_timestamp_seconds"]; ok {
		t.Error("a blocked run must not record a last success")
	}
}
