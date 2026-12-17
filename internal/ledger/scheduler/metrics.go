package scheduler

import (
	"context"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	meterName             = "github.com/kumi-blocks/kura/scheduler"
	executedMetricName    = "kura_scheduled_transactions_total"
	overdueMetricName     = "kura_scheduled_overdue_seconds"
	lastSuccessMetricName = "kura_scheduler_last_success_timestamp_seconds"

	outcomePosted = "posted"
	outcomeFailed = "failed"
)

type MetricRecorder struct {
	executed    metric.Int64Counter
	overdue     metric.Float64Gauge
	lastSuccess metric.Int64Gauge
}

func NewMetricRecorder(provider metric.MeterProvider) (*MetricRecorder, error) {
	if provider == nil {
		provider = otel.GetMeterProvider()
	}
	meter := provider.Meter(meterName)
	executed, err := meter.Int64Counter(executedMetricName,
		metric.WithDescription("Scheduled transactions the scheduler executed, by outcome (posted or failed)."))
	if err != nil {
		return nil, err
	}
	overdue, err := meter.Float64Gauge(overdueMetricName,
		metric.WithDescription("Seconds since execute_at of the oldest scheduled transaction still due; 0 when none is left."))
	if err != nil {
		return nil, err
	}
	lastSuccess, err := meter.Int64Gauge(lastSuccessMetricName,
		metric.WithDescription("Unix time of the last scheduler run that finished without an error."))
	if err != nil {
		return nil, err
	}
	return &MetricRecorder{executed: executed, overdue: overdue, lastSuccess: lastSuccess}, nil
}

func (r *MetricRecorder) RecordExecuted(ctx context.Context, tenantID, outcome string, count int) {
	r.executed.Add(ctx, int64(count), metric.WithAttributes(attribute.String("tenant_id", tenantID), attribute.String("outcome", outcome)))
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
