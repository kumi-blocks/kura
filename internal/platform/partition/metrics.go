package partition

import (
	"context"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	meterName             = "github.com/kumi-blocks/kura/partition"
	horizonMetricName     = "kura_partition_horizon_months"
	defaultRowsMetricName = "kura_partition_default_rows"
	lastSuccessMetricName = "kura_partition_last_success_timestamp_seconds"
)

type MetricRecorder struct {
	horizon     metric.Int64Gauge
	defaultRows metric.Int64Gauge
	lastSuccess metric.Int64Gauge
}

func NewMetricRecorder(provider metric.MeterProvider) (*MetricRecorder, error) {
	if provider == nil {
		provider = otel.GetMeterProvider()
	}
	meter := provider.Meter(meterName)
	horizon, err := meter.Int64Gauge(horizonMetricName,
		metric.WithDescription("Months after the current one covered by monthly partitions without a gap; -1 when the current month has none."))
	if err != nil {
		return nil, err
	}
	defaultRows, err := meter.Int64Gauge(defaultRowsMetricName,
		metric.WithDescription("Rows of every tenant in the DEFAULT partition, as of its last ANALYZE; any row blocks creating the partition of its month."))
	if err != nil {
		return nil, err
	}
	lastSuccess, err := meter.Int64Gauge(lastSuccessMetricName,
		metric.WithDescription("Unix time of the last run that kept every partitioned table without an error."))
	if err != nil {
		return nil, err
	}
	return &MetricRecorder{horizon: horizon, defaultRows: defaultRows, lastSuccess: lastSuccess}, nil
}

func (r *MetricRecorder) RecordHorizon(ctx context.Context, schema, table string, months int) {
	r.horizon.Record(ctx, int64(months), withTable(schema, table))
}

func (r *MetricRecorder) RecordDefaultRows(ctx context.Context, schema, table string, rows int64) {
	r.defaultRows.Record(ctx, rows, withTable(schema, table))
}

func (r *MetricRecorder) RecordSuccess(ctx context.Context, at time.Time) {
	r.lastSuccess.Record(ctx, at.Unix())
}

func withTable(schema, table string) metric.MeasurementOption {
	return metric.WithAttributes(attribute.String("schema", schema), attribute.String("table", table))
}
