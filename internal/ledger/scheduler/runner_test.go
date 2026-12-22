package scheduler

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/kumi-blocks/kura/internal/ledger/command"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
)

var now = time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

type admitAll struct{}

func (admitAll) AdmitPosting(context.Context) error { return nil }

type stubStore struct {
	oldest  *time.Time
	readErr error
	tenant  tenancy.Tenant
}

func (s *stubStore) RunInTx(ctx context.Context, fn func(ctx context.Context, tx domain.PostingTx) error) error {
	s.tenant, _ = tenancy.FromContext(ctx)
	return fn(ctx, stubTx{store: s})
}

type stubTx struct {
	domain.PostingTx
	store *stubStore
}

func (stubTx) LockNextDueScheduledTransaction(context.Context, time.Time, []ids.UUID) (domain.ScheduledTransaction, bool, error) {
	return domain.ScheduledTransaction{}, false, nil
}

func (t stubTx) ReadOldestDueExecution(context.Context, time.Time) (*time.Time, error) {
	return t.store.oldest, t.store.readErr
}

func newRunner(t *testing.T, store *stubStore) (*Runner, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	recorder, err := NewMetricRecorder(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	if err != nil {
		t.Fatal(err)
	}
	c := clock.NewFake(now)
	runner, err := NewRunner(Options{Post: command.NewPostDueScheduledTransactions(store, admitAll{}, c), Batch: 10, Recorder: recorder, Clock: c, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	return runner, reader
}

func readGauges(t *testing.T, reader *sdkmetric.ManualReader) map[string]float64 {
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
			}
		}
	}
	return got
}

func TestPostTenantRecordsOverdueAndSuccessInTheTenant(t *testing.T) {
	oldest := now.Add(-90 * time.Second)
	store := &stubStore{oldest: &oldest}
	runner, reader := newRunner(t, store)
	tenant := tenancy.Tenant{ID: ids.NewV7()}

	if err := runner.PostTenant(context.Background(), tenant); err != nil {
		t.Fatal(err)
	}

	if store.tenant.ID != tenant.ID {
		t.Fatalf("ran in tenant %s, want %s", store.tenant.ID, tenant.ID)
	}
	gauges := readGauges(t, reader)
	if gauges[overdueMetricName] != 90 || gauges[lastSuccessMetricName] != float64(now.Unix()) {
		t.Fatalf("gauges %v, want overdue 90 and last success %d", gauges, now.Unix())
	}
}

func TestPostTenantReturnsTheErrorWithoutRecordingSuccess(t *testing.T) {
	runner, reader := newRunner(t, &stubStore{readErr: errors.New("database down")})

	if err := runner.PostTenant(context.Background(), tenancy.Tenant{ID: ids.NewV7()}); err == nil {
		t.Fatal("want the store error")
	}
	if _, recorded := readGauges(t, reader)[lastSuccessMetricName]; recorded {
		t.Fatal("success recorded for a failed run")
	}
}

func TestRecordExecutedCountsByOutcome(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	recorder, err := NewMetricRecorder(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	if err != nil {
		t.Fatal(err)
	}
	recorder.RecordExecuted(context.Background(), "acme", outcomePosted, 3)
	recorder.RecordExecuted(context.Background(), "acme", outcomeFailed, 1)

	var data metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &data); err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			if sum, ok := m.Data.(metricdata.Sum[int64]); ok && m.Name == executedMetricName {
				for _, point := range sum.DataPoints {
					outcome, _ := point.Attributes.Value("outcome")
					got[outcome.AsString()] = point.Value
				}
			}
		}
	}
	if got[outcomePosted] != 3 || got[outcomeFailed] != 1 {
		t.Fatalf("counts %v, want posted 3 and failed 1", got)
	}
}

func TestNewRunnerRefusesIncompleteOptions(t *testing.T) {
	if _, err := NewRunner(Options{}); err == nil {
		t.Fatal("want an error without dependencies")
	}
	c := clock.NewFake(now)
	recorder, _ := NewMetricRecorder(nil)
	if _, err := NewRunner(Options{Post: command.NewPostDueScheduledTransactions(&stubStore{}, admitAll{}, c), Recorder: recorder, Clock: c, Logger: slog.New(slog.DiscardHandler)}); err == nil {
		t.Fatal("want an error for batch 0")
	}
}
