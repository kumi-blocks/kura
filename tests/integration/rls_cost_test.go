//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

const (
	costTenants      = 20
	costTransactions = 100_000
	costBalances     = 2_000
	costRuns         = 300
	costSchema       = tenantSchemaA
)

const costSeed = `
CREATE TEMP TABLE cost_tenants AS
    SELECT n, gen_random_uuid() AS tid, gen_random_uuid() AS account FROM generate_series(0, {tenants} - 1) n;
INSERT INTO {read}.transactions (id, tenant_id, version, body, created_at)
    SELECT uuidv7(), t.tid, 1, jsonb_build_object('ledger_id', gen_random_uuid(), 'entries', '[]'::jsonb), now() - make_interval(secs => {transactions} - i)
    FROM generate_series(1, {transactions}) i JOIN cost_tenants t ON t.n = i % {tenants};
INSERT INTO {read}.statement_entries (account_id, asset_code, balance_key, version, tenant_id, entry_id, transaction_id, kind, direction, amount, balance_before, balance_after, created_at)
    SELECT t.account, 'BRL', 'default', row_number() OVER (PARTITION BY x.tenant_id ORDER BY x.id), x.tenant_id, gen_random_uuid(), x.id, 'posting', 'credit', 1, 0, 1, x.created_at
    FROM {read}.transactions x JOIN cost_tenants t ON t.tid = x.tenant_id;
INSERT INTO {read}.balances (account_id, asset_code, balance_key, tenant_id, version)
    SELECT account, 'BRL', 'default', tid, {transactions} / {tenants} FROM cost_tenants
    UNION ALL SELECT gen_random_uuid(), 'BRL', 'default', tid, 1 FROM cost_tenants, generate_series(2, {balances});
SET session_replication_role = replica;
INSERT INTO {ledger}.balances (account_id, asset_code, balance_key, tenant_id, version)
    SELECT account_id, asset_code, balance_key, tenant_id, version FROM {read}.balances;
SET session_replication_role = DEFAULT;
ANALYZE {read}.transactions, {read}.statement_entries, {read}.balances, {ledger}.balances;
`

type costQuery struct {
	name     string
	schema   string
	sql      string
	filtered string
	args     func(tenant, account, transaction string) []any
}

var costQueries = []costQuery{
	{
		name: "transação por id (read)", schema: "read",
		sql:      `SELECT id, version, created_at, body FROM transactions WHERE id = $1`,
		filtered: `SELECT id, version, created_at, body FROM transactions WHERE id = $1 AND tenant_id = $2`,
		args:     func(tenant, _, transaction string) []any { return []any{transaction, tenant} },
	},
	{
		name: "página de transações, 51 linhas (read)", schema: "read",
		sql: `SELECT id, version, created_at, body FROM transactions
			WHERE ($1::uuid IS NULL OR id < $1) AND ($2::uuid IS NULL OR (body->>'ledger_id')::uuid = $2)
			  AND ($3::text IS NULL OR body->>'external_id' = $3) ORDER BY id DESC LIMIT 51`,
		filtered: `SELECT id, version, created_at, body FROM transactions
			WHERE ($1::uuid IS NULL OR id < $1) AND ($2::uuid IS NULL OR (body->>'ledger_id')::uuid = $2)
			  AND ($3::text IS NULL OR body->>'external_id' = $3) AND tenant_id = $4 ORDER BY id DESC LIMIT 51`,
		args: func(tenant, _, _ string) []any { return []any{nil, nil, nil, tenant} },
	},
	{
		name: "extrato, 51 linhas (read)", schema: "read",
		sql: `SELECT e.version, e.amount, e.created_at, (t.body->>'group_id')::uuid FROM statement_entries e
			LEFT JOIN transactions t ON t.id = e.transaction_id AND t.tenant_id = e.tenant_id
			WHERE e.account_id = $1 AND e.asset_code = 'BRL' AND e.balance_key = 'default'
			  AND e.version <= (SELECT b.version FROM balances b WHERE b.account_id = e.account_id AND b.asset_code = e.asset_code AND b.balance_key = e.balance_key)
			ORDER BY e.version DESC LIMIT 51`,
		filtered: `SELECT e.version, e.amount, e.created_at, (t.body->>'group_id')::uuid FROM statement_entries e
			LEFT JOIN transactions t ON t.id = e.transaction_id AND t.tenant_id = e.tenant_id
			WHERE e.account_id = $1 AND e.asset_code = 'BRL' AND e.balance_key = 'default' AND e.tenant_id = $2
			  AND e.version <= (SELECT b.version FROM balances b WHERE b.account_id = e.account_id AND b.asset_code = e.asset_code AND b.balance_key = e.balance_key AND b.tenant_id = e.tenant_id)
			ORDER BY e.version DESC LIMIT 51`,
		args: func(tenant, account, _ string) []any { return []any{account, tenant} },
	},
	{
		name: "saldo da conta (read)", schema: "read",
		sql:      `SELECT posted, on_hold, version FROM balances WHERE account_id = $1 AND asset_code = 'BRL' AND balance_key = 'default'`,
		filtered: `SELECT posted, on_hold, version FROM balances WHERE account_id = $1 AND asset_code = 'BRL' AND balance_key = 'default' AND tenant_id = $2`,
		args:     func(tenant, account, _ string) []any { return []any{account, tenant} },
	},
	{
		name: "trava do saldo, FOR UPDATE (ledger)", schema: "ledger",
		sql:      `SELECT posted, on_hold, version FROM balances WHERE account_id = $1 AND asset_code = 'BRL' AND balance_key = 'default' FOR UPDATE`,
		filtered: `SELECT posted, on_hold, version FROM balances WHERE account_id = $1 AND asset_code = 'BRL' AND balance_key = 'default' AND tenant_id = $2 FOR UPDATE`,
		args:     func(tenant, account, _ string) []any { return []any{account, tenant} },
	},
}

type costSample struct {
	planning  []float64
	execution []float64
	plan      string
}

// TestMeasureRLSCost measures, with EXPLAIN ANALYZE, the main queries without RLS (superuser, with and without the
// tenant filter written in the query) and with RLS (application role, kumi.tenant_id set), with many tenants in one
// schema. It only runs with KURA_RLS_COST=1; KURA_RLS_COST_OUT writes the table to a file.
func TestMeasureRLSCost(t *testing.T) {
	if os.Getenv("KURA_RLS_COST") == "" {
		t.Skip("set KURA_RLS_COST=1 to measure the cost of row level security")
	}
	ctx := context.Background()
	db, err := createMigratedDatabase(ctx, "kura_rls_cost", sharedTenants)
	if err != nil {
		t.Fatal(err)
	}
	admin := connect(t, db.adminURL)
	seed := strings.NewReplacer("{tenants}", fmt.Sprint(costTenants), "{transactions}", fmt.Sprint(costTransactions),
		"{balances}", fmt.Sprint(costBalances), "{read}", costSchema+"_read", "{ledger}", costSchema+"_ledger").Replace(costSeed)
	if _, err := admin.Exec(ctx, seed); err != nil {
		t.Fatalf("seed: %v", err)
	}
	var tenant, account, transaction string
	if err := admin.QueryRow(ctx, `SELECT t.tid::text, t.account::text, (SELECT x.id::text FROM `+costSchema+`_read.transactions x
		WHERE x.tenant_id = t.tid ORDER BY x.id LIMIT 1 OFFSET 2000) FROM cost_tenants t WHERE t.n = 7`).Scan(&tenant, &account, &transaction); err != nil {
		t.Fatal(err)
	}
	app := connect(t, db.appURL)

	var report strings.Builder
	fmt.Fprintf(&report, "%d tenants no mesmo schema, %d transações, %d saldos por tenant; mediana (p95) de planejamento + execução em ms, %d execuções\n\n",
		costTenants, costTransactions, costBalances, costRuns)
	report.WriteString("| Consulta | sem RLS, sem filtro | sem RLS, `tenant_id` na consulta | com RLS | plano com RLS |\n|---|---|---|---|---|\n")
	for _, q := range costQueries {
		args := q.args(tenant, account, transaction)
		bare := measureQuery(t, admin, q.schema, "", q.sql, args[:countParams(q.sql)])
		filtered := measureQuery(t, admin, q.schema, "", q.filtered, args)
		scoped := measureQuery(t, app, q.schema, tenant, q.sql, args[:countParams(q.sql)])
		fmt.Fprintf(&report, "| %s | %s | %s | %s | %s |\n", q.name, describeCost(bare), describeCost(filtered), describeCost(scoped), scoped.plan)
	}
	t.Log("\n" + report.String())
	if out := os.Getenv("KURA_RLS_COST_OUT"); out != "" {
		if err := os.WriteFile(out, []byte(report.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func countParams(sql string) int {
	n := 0
	for i := 1; strings.Contains(sql, fmt.Sprintf("$%d", i)); i++ {
		n = i
	}
	return n
}

func measureQuery(t *testing.T, conn *pgx.Conn, group, tenant, sql string, args []any) costSample {
	t.Helper()
	ctx := context.Background()
	var sample costSample
	for run := range costRuns + 20 {
		tx, err := conn.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, "SELECT set_config('search_path', $1, true), set_config('kumi.tenant_id', $2, true)", costSchema+"_"+group, tenant); err != nil {
			t.Fatal(err)
		}
		var raw []byte
		if err := tx.QueryRow(ctx, "EXPLAIN (ANALYZE, FORMAT JSON) "+sql, args...).Scan(&raw); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		if err := tx.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
		var explained []struct {
			Plan          map[string]any `json:"Plan"`
			PlanningTime  float64        `json:"Planning Time"`
			ExecutionTime float64        `json:"Execution Time"`
		}
		if err := json.Unmarshal(raw, &explained); err != nil {
			t.Fatal(err)
		}
		if run < 20 {
			continue
		}
		sample.planning = append(sample.planning, explained[0].PlanningTime)
		sample.execution = append(sample.execution, explained[0].ExecutionTime)
		sample.plan = describePlan(explained[0].Plan)
	}
	return sample
}

func describePlan(node map[string]any) string {
	var parts []string
	var walk func(map[string]any)
	walk = func(n map[string]any) {
		part, _ := n["Node Type"].(string)
		if index, ok := n["Index Name"].(string); ok {
			part += " " + index
		}
		if removed, ok := n["Rows Removed by Filter"].(float64); ok && removed > 0 {
			part += fmt.Sprintf(" (filtro descartou %.0f)", removed)
		}
		if relation, ok := n["Relation Name"].(string); ok || strings.Contains(part, "Scan") {
			if ok && !strings.Contains(part, "Index") {
				part += " " + relation
			}
			parts = append(parts, part)
		}
		children, _ := n["Plans"].([]any)
		for _, child := range children {
			if c, ok := child.(map[string]any); ok {
				walk(c)
			}
		}
	}
	walk(node)
	return strings.Join(parts, "; ")
}

func describeCost(s costSample) string {
	total := make([]float64, len(s.execution))
	for i := range s.execution {
		total[i] = s.planning[i] + s.execution[i]
	}
	slices.Sort(total)
	return fmt.Sprintf("%.3f (%.3f)", total[len(total)/2], total[len(total)*95/100])
}
