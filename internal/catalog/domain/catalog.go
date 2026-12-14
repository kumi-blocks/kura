package domain

import "context"

type CatalogUnitOfWork interface {
	RunInTx(ctx context.Context, fn func(ctx context.Context) error) error
}

type CatalogEvent struct {
	AggregateType string
	AggregateID   string
	Version       int64
	Verb          string
	Subject       any
}

type CatalogEventRecorder interface {
	RecordEvent(ctx context.Context, event CatalogEvent) error
}
