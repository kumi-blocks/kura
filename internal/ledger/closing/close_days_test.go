package closing

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/kumi-blocks/kura/internal/ledger/domain"
)

const delay = 5 * time.Minute

type fakeStore struct {
	ledgers   []Ledger
	closed    map[ids.UUID][]Report
	published []Report
	activity  map[time.Time]Activity
	readErr   error
	lockLost  bool
	saveLost  bool
	tenant    tenancy.Tenant
}

func newFakeStore(ledgers ...Ledger) *fakeStore {
	return &fakeStore{ledgers: ledgers, closed: map[ids.UUID][]Report{}, activity: map[time.Time]Activity{}}
}

func (s *fakeStore) RunInTx(ctx context.Context, fn func(ctx context.Context, tx Tx) error) error {
	s.tenant, _ = tenancy.FromContext(ctx)
	tx := &fakeTx{store: s, closed: map[ids.UUID][]Report{}}
	for id, reports := range s.closed {
		tx.closed[id] = append([]Report(nil), reports...)
	}
	if err := fn(ctx, tx); err != nil {
		return err
	}
	s.closed = tx.closed
	s.published = append(s.published, tx.published...)
	return nil
}

type fakeTx struct {
	store     *fakeStore
	closed    map[ids.UUID][]Report
	published []Report
}

func (t *fakeTx) ListLedgers(context.Context) ([]Ledger, error) { return t.store.ledgers, nil }

func (t *fakeTx) ReadLastClosedDay(_ context.Context, ledgerID ids.UUID) (*time.Time, error) {
	reports := t.closed[ledgerID]
	if len(reports) == 0 {
		return nil, nil
	}
	return &reports[len(reports)-1].Day, nil
}

func (t *fakeTx) TryLockLedger(context.Context, ids.UUID) (bool, error) {
	return !t.store.lockLost, nil
}

func (t *fakeTx) ReadActivity(_ context.Context, _ ids.UUID, startsAt, _ time.Time) (Activity, error) {
	return t.store.activity[startsAt], t.store.readErr
}

func (t *fakeTx) ReadPreviousCloses(_ context.Context, ledgerID ids.UUID, _ time.Time, refs []domain.BalanceRef) ([]Closing, error) {
	var out []Closing
	for _, ref := range refs {
		for _, report := range t.closed[ledgerID] {
			for _, b := range report.Balances {
				if b.Ref == ref {
					out = append(out, Closing{Ref: ref, Posted: b.ClosingPosted, OnHold: b.ClosingOnHold})
				}
			}
		}
	}
	return out, nil
}

func (t *fakeTx) SaveDailyClose(_ context.Context, report Report) (bool, error) {
	if t.store.saveLost {
		return false, nil
	}
	t.closed[report.LedgerID] = append(t.closed[report.LedgerID], report)
	return true, nil
}

func (t *fakeTx) PublishDailyClose(_ context.Context, report Report) error {
	t.published = append(t.published, report)
	return nil
}

var (
	paulista = Ledger{ID: ledgerID, Timezone: "America/Sao_Paulo", CreatedAt: time.Date(2027, 1, 14, 15, 0, 0, 0, time.UTC)}
	// afterThirdDay is five minutes and one second past the end of 2027-01-16 in Sao Paulo.
	afterThirdDay = time.Date(2027, 1, 17, 3, 5, 1, 0, time.UTC)
)

func TestCloseDaysClosesEveryDueDayInOrderFromTheCreationDay(t *testing.T) {
	store := newFakeStore(paulista)
	store.activity[startsAt] = cleanDay()
	out, err := NewCloseDays(store, clock.NewFake(afterThirdDay), delay).Execute(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Failed) != 0 || out.Lag != 0 {
		t.Fatalf("failed %v, lag %s", out.Failed, out.Lag)
	}
	expectDays(t, out.Closed, "2027-01-14", "2027-01-15", "2027-01-16")
	if out.Closed[0].Status != StatusBalanced || len(out.Closed[0].Balances) != 0 {
		t.Fatalf("empty first day %+v", out.Closed[0])
	}
	if out.Closed[1].Status != StatusUnbalanced || len(out.Closed[1].Balances) != 3 {
		t.Fatalf("second day, whose balances opened without a previous close, is %s with %d balances", out.Closed[1].Status, len(out.Closed[1].Balances))
	}
	if !out.Closed[2].ClosedAt.Equal(afterThirdDay) || out.Closed[2].Timezone != "America/Sao_Paulo" {
		t.Fatalf("third day %+v", out.Closed[2])
	}
	if len(store.published) != 3 {
		t.Fatalf("published %d closes", len(store.published))
	}

	again, err := NewCloseDays(store, clock.NewFake(afterThirdDay.Add(time.Hour)), delay).Execute(context.Background())
	if err != nil || len(again.Closed) != 0 {
		t.Fatalf("rerun closed %d days: %v", len(again.Closed), err)
	}
}

func expectDays(t *testing.T, reports []Report, want ...string) {
	t.Helper()
	days := make([]string, 0, len(reports))
	for _, report := range reports {
		days = append(days, FormatDay(report.Day))
	}
	if strings.Join(days, " ") != strings.Join(want, " ") {
		t.Fatalf("closed %v, want %v", days, want)
	}
}

func TestCloseDaysWaitsForTheDelayAfterTheDayEnds(t *testing.T) {
	store := newFakeStore(paulista)
	out, err := NewCloseDays(store, clock.NewFake(time.Date(2027, 1, 15, 3, 4, 59, 0, time.UTC)), delay).Execute(context.Background())
	if err != nil || len(out.Closed) != 0 || out.Lag != 0 {
		t.Fatalf("closed %d, lag %s, err %v", len(out.Closed), out.Lag, err)
	}
}

func TestCloseDaysSkipsALedgerAnotherWorkerIsClosing(t *testing.T) {
	for name, store := range map[string]*fakeStore{
		"lock taken":            {ledgers: []Ledger{paulista}, closed: map[ids.UUID][]Report{}, lockLost: true},
		"closed while it built": {ledgers: []Ledger{paulista}, closed: map[ids.UUID][]Report{}, saveLost: true},
	} {
		out, err := NewCloseDays(store, clock.NewFake(afterThirdDay), delay).Execute(context.Background())
		if err != nil || len(out.Closed) != 0 || len(out.Failed) != 0 {
			t.Fatalf("%s: closed %d, failed %v, err %v", name, len(out.Closed), out.Failed, err)
		}
		if want := afterThirdDay.Sub(time.Date(2027, 1, 15, 3, 5, 0, 0, time.UTC)); out.Lag != want {
			t.Fatalf("%s: lag %s, want %s", name, out.Lag, want)
		}
	}
}

func TestCloseDaysReportsAFailedLedgerAndGoesOn(t *testing.T) {
	broken := Ledger{ID: ids.NewV7(), Timezone: "Mars/Olympus_Mons", CreatedAt: paulista.CreatedAt}
	store := newFakeStore(broken, paulista)
	out, err := NewCloseDays(store, clock.NewFake(afterThirdDay), delay).Execute(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if out.Failed[broken.ID] == nil || len(out.Closed) != 3 {
		t.Fatalf("failed %v, closed %d", out.Failed, len(out.Closed))
	}

	store = newFakeStore(paulista)
	store.readErr = errors.New("statement timeout")
	out, err = NewCloseDays(store, clock.NewFake(afterThirdDay), delay).Execute(context.Background())
	if err != nil || out.Failed[paulista.ID] == nil || len(store.closed[paulista.ID]) != 0 {
		t.Fatalf("failed %v, closed %v, err %v", out.Failed, store.closed, err)
	}
	if out.Lag <= 0 {
		t.Fatalf("lag %s after a failed close, want positive", out.Lag)
	}
}

func newRunner(t *testing.T, store *fakeStore) (*Runner, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	recorder, err := NewMetricRecorder(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	if err != nil {
		t.Fatal(err)
	}
	c := clock.NewFake(afterThirdDay)
	runner, err := NewRunner(Options{Close: NewCloseDays(store, c, delay), Recorder: recorder, Clock: c, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	return runner, reader
}

func readMetrics(t *testing.T, reader *sdkmetric.ManualReader) map[string]float64 {
	t.Helper()
	var data metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &data); err != nil {
		t.Fatal(err)
	}
	got := map[string]float64{}
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			switch g := m.Data.(type) {
			case metricdata.Gauge[float64]:
				got[m.Name] = g.DataPoints[0].Value
			case metricdata.Gauge[int64]:
				got[m.Name] = float64(g.DataPoints[0].Value)
			case metricdata.Sum[int64]:
				got[m.Name] = float64(g.DataPoints[0].Value)
			}
		}
	}
	return got
}

func TestCloseTenantRecordsUnbalancedLagAndSuccessInTheTenant(t *testing.T) {
	store := newFakeStore(paulista)
	store.activity[startsAt] = cleanDay()
	runner, reader := newRunner(t, store)
	tenant := tenancy.Tenant{ID: ids.NewV7(), Resources: tenancy.Resources{Schema: "acme"}}

	if err := runner.CloseTenant(context.Background(), tenant); err != nil {
		t.Fatal(err)
	}

	if store.tenant.ID != tenant.ID {
		t.Fatalf("ran in tenant %s, want %s", store.tenant.ID, tenant.ID)
	}
	got := readMetrics(t, reader)
	if got[unbalancedMetricName] != 1 || got[lagMetricName] != 0 || got[lastSuccessMetricName] != float64(afterThirdDay.Unix()) {
		t.Fatalf("metrics %v", got)
	}
}

func TestCloseTenantDoesNotRecordSuccessWhenALedgerFails(t *testing.T) {
	store := newFakeStore(paulista)
	store.readErr = errors.New("database down")
	runner, reader := newRunner(t, store)

	if err := runner.CloseTenant(context.Background(), tenancy.Tenant{ID: ids.NewV7(), Resources: tenancy.Resources{Schema: "acme"}}); err != nil {
		t.Fatal(err)
	}
	got := readMetrics(t, reader)
	if _, recorded := got[lastSuccessMetricName]; recorded {
		t.Fatal("success recorded for a failed run")
	}
	if got[lagMetricName] <= 0 {
		t.Fatalf("lag %v, want positive", got[lagMetricName])
	}
}

func TestNewRunnerRefusesIncompleteOptions(t *testing.T) {
	if _, err := NewRunner(Options{}); err == nil {
		t.Fatal("want an error without dependencies")
	}
}
