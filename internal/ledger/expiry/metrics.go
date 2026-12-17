package expiry

import (
	"context"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	meterName             = "github.com/kumi-blocks/kura/expiry"
	expiredMetricName     = "kura_holds_expired_total"
	overdueMetricName     = "kura_hold_expiry_overdue_seconds"
	lastSuccessMetricName = "kura_hold_expiry_last_success_timestamp_seconds"
)

type MetricRecorder struct {
	expired     metric.Int64Counter
	overdue     metric.Float64Gauge
	lastSuccess metric.Int64Gauge
}

func NewMetricRecorder(provider metric.MeterProvider) (*MetricRecorder, error) {
	if provider == nil {
		provider = otel.GetMeterProvider()
	}
	meter := provider.Meter(meterName)
	expired, err := meter.Int64Counter(expiredMetricName,
		metric.WithDescription("Holds canceled by the expiry worker because their deadline passed."))
	if err != nil {
		return nil, err
	}
	overdue, err := meter.Float64Gauge(overdueMetricName,
		metric.WithDescription("Seconds since the deadline of the oldest hold still pending past it; 0 when none is left."))
	if err != nil {
		return nil, err
	}
	lastSuccess, err := meter.Int64Gauge(lastSuccessMetricName,
		metric.WithDescription("Unix time of the last expiry run that finished without an error."))
	if err != nil {
		return nil, err
	}
	return &MetricRecorder{expired: expired, overdue: overdue, lastSuccess: lastSuccess}, nil
}

func (r *MetricRecorder) RecordExpired(ctx context.Context, tenantID string, count int) {
	r.expired.Add(ctx, int64(count), withTenant(tenantID))
}

func (r *MetricRecorder) RecordOverdue(ctx context.Context, tenantID string, overdue time.Duration) {
	r.overdue.Record(ctx, overdue.Seconds(), withTenant(tenantID))
}

func (r *MetricRecorder) RecordSuccess(ctx context.Context, tenantID string, at time.Time) {
	r.lastSuccess.Record(ctx, at.Unix(), withTenant(tenantID))
}

func withTenant(tenantID string) metric.MeasurementOption {
	return metric.WithAttributes(attribute.String("tenant_id", tenantID))
}
