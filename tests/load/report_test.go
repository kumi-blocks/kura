//go:build integration && load

package load

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-testkit/go/pgtest"
)

func report(t *testing.T, admin *pgx.Conn, scenarios []*scenario, roundTrip time.Duration) {
	t.Helper()
	ctx := context.Background()
	var version string
	if err := admin.QueryRow(ctx, "SHOW server_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	fmt.Fprintf(&out, "## Carga: POST /v1/transactions, rede de %s\n\n", roundTrip)
	fmt.Fprintf(&out, "Mediana de %d rodadas de %s [mínimo a máximo]. %d contas por tenant, duas pernas por lançamento, pool de %d conexões, fsync ligado.\n\n",
		rounds, roundDuration, accountCount, poolConns)
	fmt.Fprintf(&out, "Máquina: %s, %d CPUs, %s, Postgres %s.\n\n", readCPUModel(), runtime.NumCPU(), runtime.Version(), version)
	out.WriteString("| Cenário | Carga | Lançamentos/s | Medidos | p50 (ms) | p95 (ms) | p99 (ms) | Espera média pelo pool (ms) | Erros | CPU da máquina | Esperas das conexões |\n|---|---|---|---|---|---|---|---|---|---|---|\n")
	for _, s := range scenarios {
		writeRows(&out, s.name, fmt.Sprintf("teto, %d chamadores", callers), s.closed)
		for _, rate := range s.rates {
			writeRows(&out, s.name, fmt.Sprintf("%.0f/s", rate), s.open[rate])
		}
	}
	var (
		fsyncs    int64
		fsyncTime float64
	)
	if err := admin.QueryRow(ctx, `SELECT coalesce(sum(fsyncs), 0)::bigint, coalesce(sum(fsync_time), 0)
FROM pg_stat_io WHERE object = 'wal'`).Scan(&fsyncs, &fsyncTime); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(&out, "\n%d fsyncs do WAL, %.2f ms em média. Lançamentos gravados:", fsyncs, fsyncTime/float64(max(fsyncs, 1)))
	for _, s := range scenarios {
		var posted int64
		for _, b := range s.listBooks() {
			posted += b.posted.Load()
		}
		fmt.Fprintf(&out, " %d em %s;", posted, s.name)
	}
	out.WriteString("\n")
	writeStatements(t, &out, admin)
	t.Log("\n" + out.String())
	if path := os.Getenv("GITHUB_STEP_SUMMARY"); path != "" {
		if err := appendFile(path, out.String()); err != nil {
			t.Fatal(err)
		}
	}
}

func appendFile(path, text string) error {
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err = file.WriteString(text + "\n"); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

func readCPUModel() string {
	raw, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return runtime.GOARCH
	}
	for line := range strings.Lines(string(raw)) {
		if name, value, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(name) == "model name" {
			return strings.TrimSpace(value)
		}
	}
	return runtime.GOARCH
}

// The planning is per call, as the execution: mean_plan_time is per plan, and a cached plan has none.
const selectStatements = `SELECT calls, total_plan_time / calls, mean_exec_time, total_plan_time + total_exec_time,
shared_blks_hit / calls, left(regexp_replace(query, '\s+', ' ', 'g'), 110)
FROM public.pg_stat_statements s JOIN pg_roles r ON r.oid = s.userid
WHERE r.rolname = $1 ORDER BY 4 DESC LIMIT 18`

// writeStatements shows where the database spent its time, waits for locks included.
func writeStatements(t *testing.T, out *strings.Builder, admin *pgx.Conn) {
	t.Helper()
	rows, err := admin.Query(context.Background(), selectStatements, pgtest.AppRole)
	if err != nil {
		t.Fatal(err)
	}
	out.WriteString("\n| Chamadas | Planejar (ms) | Executar (ms) | Total (ms) | Blocos por chamada | Consulta |\n|---|---|---|---|---|---|\n")
	var (
		calls, blocks     int64
		plan, exec, total float64
		query             string
	)
	if _, err = pgx.ForEachRow(rows, []any{&calls, &plan, &exec, &total, &blocks, &query}, func() error {
		fmt.Fprintf(out, "| %d | %.3f | %.3f | %.0f | %d | `%s` |\n", calls, plan, exec, total, blocks, strings.ReplaceAll(query, "|", "\\|"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// writeRows tells the two kinds of transaction apart: in the mixed scenario, one pays for the queue of the other.
func writeRows(out *strings.Builder, name, load string, runs []run) {
	for _, kind := range []struct {
		name      string
		latencies func(run) []time.Duration
	}{
		{"na conta disputada", func(r run) []time.Duration { return r.contended }},
		{"nas contas distintas", func(r run) []time.Duration { return r.distinct }},
	} {
		if slices.ContainsFunc(runs, func(r run) bool { return len(kind.latencies(r)) == 0 }) {
			continue
		}
		quantile := func(q float64) string {
			return describe(runs, "%.1f", func(r run) float64 { return readQuantile(kind.latencies(r), q) })
		}
		fmt.Fprintf(out, "| %s | %s | %s | %s | %s | %s | %s | %s | %s | %.0f%% | %s |\n", name, load,
			describe(runs, "%.0f", func(r run) float64 { return r.perSecond }), kind.name, quantile(0.5), quantile(0.95), quantile(0.99),
			describe(runs, "%.1f", func(r run) float64 { return float64(r.poolWait) / float64(time.Millisecond) }),
			describeFailures(runs), 100*readMedian(runs, func(r run) float64 { return r.hostBusy }), describeWaits(runs))
	}
}

func describeFailures(runs []run) string {
	total, failed, reasons := 0, 0, map[string]int{}
	for _, r := range runs {
		total += r.countAll()
		for reason, count := range r.failures {
			reasons[reason] += count
			failed += count
		}
	}
	text := fmt.Sprintf("%.2f%% (%d de %d)", 100*float64(failed)/float64(total), failed, total)
	for _, reason := range sortByCount(reasons) {
		text += fmt.Sprintf(", %s: %d", reason, reasons[reason])
	}
	return text
}

func describeWaits(runs []run) string {
	totals, sum := map[string]int{}, 0
	for _, r := range runs {
		for name, count := range r.waits {
			totals[name] += count
			sum += count
		}
	}
	names := sortByCount(totals)
	parts := make([]string, 0, 4)
	for _, name := range names[:min(4, len(names))] {
		parts = append(parts, fmt.Sprintf("%s %.0f%%", name, 100*float64(totals[name])/float64(sum)))
	}
	return strings.Join(parts, ", ")
}

func sortByCount(counts map[string]int) []string {
	names := make([]string, 0, len(counts))
	for name := range counts {
		names = append(names, name)
	}
	slices.SortFunc(names, func(a, b string) int { return cmp.Compare(counts[b], counts[a]) })
	return names
}

func describe(runs []run, format string, read func(run) float64) string {
	values := readSorted(runs, read)
	return fmt.Sprintf(format+" ["+format+" a "+format+"]", values[len(values)/2], values[0], values[len(values)-1])
}

func readSorted(runs []run, read func(run) float64) []float64 {
	values := make([]float64, 0, len(runs))
	for _, r := range runs {
		values = append(values, read(r))
	}
	slices.Sort(values)
	return values
}

func readMedian(runs []run, read func(run) float64) float64 {
	return readSorted(runs, read)[len(runs)/2]
}

// readQuantile is in milliseconds, by nearest rank.
func readQuantile(latencies []time.Duration, q float64) float64 {
	sorted := slices.Sorted(slices.Values(latencies))
	return float64(sorted[int(math.Ceil(q*float64(len(sorted))))-1]) / float64(time.Millisecond)
}
