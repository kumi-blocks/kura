//go:build integration && load

package load

import (
	"context"
	"math/rand/v2"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-testkit/go/pgtest"
)

const (
	rounds        = 5
	roundDuration = 10 * time.Second
	warmup        = 10 * time.Second
	callers       = 32
)

// The rates are fixed, and not a share of the measured ceiling, so that two versions of Kura take the same load.
func listTraffic() []traffic {
	return []traffic{
		{name: "contas distintas", isContended: func(int64) bool { return false }, rates: []float64{100, 200}},
		{name: "mesma conta", isContended: func(int64) bool { return true }, rates: []float64{25, 50}},
		{name: "vizinho com conta disputada", isContended: func(n int64) bool { return n%2 == 0 }, hasNeighbor: true, rates: []float64{100, 200}},
	}
}

func TestLoad(t *testing.T) {
	for _, roundTrip := range []time.Duration{0, time.Millisecond} {
		t.Run("network="+roundTrip.String(), func(t *testing.T) { measureLoad(t, roundTrip) })
	}
}

func measureLoad(t *testing.T, roundTrip time.Duration) {
	admin, err := pgx.Connect(context.Background(), server.AdminURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close(context.Background()) })
	scenarios := make([]*scenario, 0, len(listTraffic()))
	for _, kind := range listTraffic() {
		s := newScenario(t, kind, roundTrip)
		s.runClosed(warmup)
		scenarios = append(scenarios, s)
	}
	// Autovacuum gets to the new tables after about a minute. Until then the plans are the ones of empty tables.
	for _, statement := range []string{"ANALYZE", "SELECT public.pg_stat_statements_reset()", "SELECT pg_stat_reset_shared('io')"} {
		if _, err := admin.Exec(context.Background(), statement); err != nil {
			t.Fatal(err)
		}
	}
	// The scenarios take turns, so that a slow minute of the machine or the growth of the tables weighs on all of them.
	for round := range rounds {
		for _, s := range scenarios {
			s.closed = append(s.closed, s.observe(t, admin, func() run { return s.runClosed(roundDuration) }))
			for _, rate := range s.rates {
				s.open[rate] = append(s.open[rate], s.observe(t, admin, func() run { return s.runOpen(rate, roundDuration, uint64(round)) }))
			}
		}
	}
	for _, s := range scenarios {
		for _, b := range s.listBooks() {
			s.requireEveryPosting(t, b)
		}
	}
	report(t, admin, scenarios, roundTrip)
}

type run struct {
	perSecond float64
	contended []time.Duration
	distinct  []time.Duration
	failures  map[string]int
	waits     map[string]int
	hostBusy  float64
	poolWait  time.Duration
}

func (r *run) countAll() int {
	total := len(r.contended) + len(r.distinct)
	for _, count := range r.failures {
		total += count
	}
	return total
}

type collector struct {
	mu sync.Mutex
	run
}

func newCollector() *collector { return &collector{run: run{failures: map[string]int{}}} }

func (c *collector) add(contended bool, latency time.Duration, failure string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case failure != "":
		c.failures[failure]++
	case contended:
		c.contended = append(c.contended, latency)
	default:
		c.distinct = append(c.distinct, latency)
	}
}

func (c *collector) finish(start time.Time) run {
	c.perSecond = float64(len(c.contended)+len(c.distinct)) / time.Since(start).Seconds()
	return c.run
}

// runClosed keeps callers transactions in flight, to find how many fit in a second.
func (s *scenario) runClosed(duration time.Duration) run {
	out := newCollector()
	var wg sync.WaitGroup
	start := time.Now()
	for range callers {
		wg.Go(func() {
			for time.Since(start) < duration {
				c := s.buildCall()
				began := time.Now()
				failure := s.send(c)
				out.add(c.contended, time.Since(began), failure)
			}
		})
	}
	wg.Wait()
	return out.finish(start)
}

// runOpen starts transactions at a fixed mean rate, whatever the answers take. The gaps are random, as of clients that
// do not know each other: even gaps would never make two transactions meet at the contended account. The seed repeats
// them in every version measured. The latency counts from the moment each transaction was due, so a stall shows in
// every one it delayed.
func (s *scenario) runOpen(rate float64, duration time.Duration, seed uint64) run {
	calls := make([]call, 0, int(rate*duration.Seconds()))
	for range cap(calls) {
		calls = append(calls, s.buildCall())
	}
	gaps := rand.New(rand.NewPCG(seed, 0))
	out := newCollector()
	var wg sync.WaitGroup
	start := time.Now()
	due := start
	for _, c := range calls {
		due = due.Add(time.Duration(gaps.ExpFloat64() / rate * float64(time.Second)))
		time.Sleep(time.Until(due))
		began := due
		wg.Go(func() {
			failure := s.send(c)
			out.add(c.contended, time.Since(began), failure)
		})
	}
	wg.Wait()
	return out.finish(start)
}

const selectWaits = `SELECT CASE WHEN wait_event IS NULL THEN 'CPU' ELSE wait_event_type || ':' || wait_event END, count(*)
FROM pg_stat_activity WHERE usename = $1 AND state <> 'idle' GROUP BY 1`

// observe runs measure and records what the busy connections waited for meanwhile, and how long a transaction waited
// for one of them.
func (s *scenario) observe(t *testing.T, admin *pgx.Conn, measure func() run) run {
	t.Helper()
	waits := map[string]int{}
	stop, stopped := make(chan struct{}), make(chan error, 1)
	go func() {
		for {
			select {
			case <-stop:
				stopped <- nil
				return
			case <-time.After(20 * time.Millisecond):
			}
			if err := countWaits(admin, waits); err != nil {
				stopped <- err
				return
			}
		}
	}()
	busy, total := readHostCPU()
	before := s.pool.Stat()
	out := measure()
	after := s.pool.Stat()
	out.poolWait = (after.AcquireDuration() - before.AcquireDuration()) / time.Duration(max(after.AcquireCount()-before.AcquireCount(), 1))
	busyAfter, totalAfter := readHostCPU()
	close(stop)
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	if totalAfter > total {
		out.hostBusy = (busyAfter - busy) / (totalAfter - total)
	}
	out.waits = waits
	if len(out.contended)+len(out.distinct) == 0 {
		t.Fatalf("no transaction was posted: %v", out.failures)
	}
	return out
}

func countWaits(admin *pgx.Conn, waits map[string]int) error {
	rows, err := admin.Query(context.Background(), selectWaits, pgtest.AppRole)
	if err != nil {
		return err
	}
	var (
		name  string
		count int
	)
	_, err = pgx.ForEachRow(rows, []any{&name, &count}, func() error {
		waits[name] += count
		return nil
	})
	return err
}

// readHostCPU is zero where there is no /proc/stat.
func readHostCPU() (busy, total float64) {
	raw, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 0
	}
	line, _, _ := strings.Cut(string(raw), "\n")
	for i, field := range strings.Fields(line)[1:] {
		value, _ := strconv.ParseFloat(field, 64)
		// Guest time, from the ninth column on, is already in user time.
		if i > 7 {
			break
		}
		total += value
		if i != 3 && i != 4 {
			busy += value
		}
	}
	return busy, total
}
