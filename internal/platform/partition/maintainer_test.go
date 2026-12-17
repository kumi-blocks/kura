package partition

import (
	"context"
	"log/slog"
	"maps"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestNewRejectsInvalidOptions(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	for name, opts := range map[string]Options{
		"no schema":        {DatabaseURL: "postgres://localhost/db"},
		"invalid schema":   {DatabaseURL: "postgres://localhost/db", Schema: "Kura"},
		"negative horizon": {DatabaseURL: "postgres://localhost/db", Schema: "kura", HorizonMonths: -1},
		"bad database":     {DatabaseURL: "postgres://localhost:notaport/db", Schema: "kura"},
	} {
		if _, err := New(logger, opts); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if _, err := New(logger, Options{DatabaseURL: "host=localhost dbname=db", Schema: "kura"}); err != nil {
		t.Fatalf("want valid options accepted, got %v", err)
	}
}

func TestMetricRecorderExportsHorizonPerTable(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	recorder, err := NewMetricRecorder(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	recorder.RecordHorizon(ctx, "kura_ledger", "transactions", 6)
	recorder.RecordHorizon(ctx, "kura_ledger", "transactions", 2)
	recorder.RecordHorizon(ctx, "kura_read", "entries", 5)
	recorder.RecordDefaultRows(ctx, "kura_read", "entries", 4)
	recorder.RecordSuccess(ctx, time.Unix(1_800_000_000, 0))

	got := readGauges(t, reader)
	want := map[string]int64{
		horizonMetricName + ":kura_ledger.transactions": 2,
		horizonMetricName + ":kura_read.entries":        5,
		defaultRowsMetricName + ":kura_read.entries":    4,
		lastSuccessMetricName + ":.":                    1_800_000_000,
	}
	if !maps.Equal(got, want) {
		t.Errorf("gauges = %v, want %v", got, want)
	}
}

func readGauges(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var data metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &data); err != nil {
		t.Fatal(err)
	}
	gauges := map[string]int64{}
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			gauge, ok := m.Data.(metricdata.Gauge[int64])
			if !ok {
				continue
			}
			for _, point := range gauge.DataPoints {
				schema, _ := point.Attributes.Value("schema")
				table, _ := point.Attributes.Value("table")
				gauges[m.Name+":"+schema.AsString()+"."+table.AsString()] = point.Value
			}
		}
	}
	return gauges
}
