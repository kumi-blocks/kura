package partition

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestNewRejectsInvalidOptions(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	tenants := []tenancy.Tenant{
		{ID: ids.NewV7(), Resources: tenancy.Resources{Schema: "tenant_b"}},
		{ID: ids.NewV7(), Resources: tenancy.Resources{Schema: "tenant_a"}},
		{ID: ids.NewV7(), Resources: tenancy.Resources{Schema: "tenant_b"}},
	}
	for name, opts := range map[string]Options{
		"no tenant":        {DatabaseURL: "postgres://localhost/db"},
		"negative horizon": {DatabaseURL: "postgres://localhost/db", Tenants: tenants, HorizonMonths: -1},
		"bad database":     {DatabaseURL: "postgres://localhost:notaport/db", Tenants: tenants},
	} {
		if _, err := New(logger, opts); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	m, err := New(logger, Options{DatabaseURL: "host=localhost dbname=db", Tenants: tenants})
	if err != nil {
		t.Fatalf("want valid options accepted, got %v", err)
	}
	if !slices.Equal(m.bases, []string{"tenant_a", "tenant_b"}) || len(m.tenants["tenant_b"]) != 2 {
		t.Errorf("bases %v, tenants %v: want each schema once with its tenants", m.bases, m.tenants)
	}
}

func TestMetricRecorderExportsHorizonPerTable(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	recorder, err := NewMetricRecorder(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	recorder.RecordHorizon(ctx, "tenant_a_ledger", "transactions", 6)
	recorder.RecordHorizon(ctx, "tenant_a_ledger", "transactions", 2)
	recorder.RecordHorizon(ctx, "tenant_b_ledger", "entries", 5)
	recorder.RecordDefaultRows(ctx, "tenant_b_ledger", "entries", 4)
	recorder.RecordSuccess(ctx, time.Unix(1_800_000_000, 0))

	got := readGauges(t, reader)
	want := map[string]int64{
		horizonMetricName + ":tenant_a_ledger.transactions": 2,
		horizonMetricName + ":tenant_b_ledger.entries":      5,
		defaultRowsMetricName + ":tenant_b_ledger.entries":  4,
		lastSuccessMetricName + ":.":                        1_800_000_000,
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
