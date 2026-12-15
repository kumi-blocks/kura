package closing

import (
	"context"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	meterName             = "github.com/kumi-labs/core-kura/closing"
	lagMetricName         = "kura_daily_close_lag_seconds"
	unbalancedMetricName  = "kura_daily_close_unbalanced_total"
	lastSuccessMetricName = "kura_closing_last_success_timestamp_seconds"
)

type MetricRecorder struct {
	lag         metric.Float64Gauge
	unbalanced  metric.Int64Counter
	lastSuccess metric.Int64Gauge
}

func NewMetricRecorder(provider metric.MeterProvider) (*MetricRecorder, error) {
	if provider == nil {
		provider = otel.GetMeterProvider()
	}
	meter := provider.Meter(meterName)
	lag, err := meter.Float64Gauge(lagMetricName,
		metric.WithDescription("Seconds the most late ledger has been due for its next daily close; 0 when every ledger is up to date."))
	if err != nil {
		return nil, err
	}
	unbalanced, err := meter.Int64Counter(unbalancedMetricName,
		metric.WithDescription("Daily closes stored as unbalanced because a check failed."))
	if err != nil {
		return nil, err
	}
	lastSuccess, err := meter.Int64Gauge(lastSuccessMetricName,
		metric.WithDescription("Unix time of the last closing run that finished without an error."))
	if err != nil {
		return nil, err
	}
	return &MetricRecorder{lag: lag, unbalanced: unbalanced, lastSuccess: lastSuccess}, nil
}

func (r *MetricRecorder) RecordLag(ctx context.Context, schema string, lag time.Duration) {
	r.lag.Record(ctx, max(lag, 0).Seconds(), withSchema(schema))
}

func (r *MetricRecorder) RecordUnbalanced(ctx context.Context, schema string, count int) {
	r.unbalanced.Add(ctx, int64(count), withSchema(schema))
}

func (r *MetricRecorder) RecordSuccess(ctx context.Context, schema string, at time.Time) {
	r.lastSuccess.Record(ctx, at.Unix(), withSchema(schema))
}

func withSchema(schema string) metric.MeasurementOption {
	return metric.WithAttributes(attribute.String("db_schema", schema))
}
