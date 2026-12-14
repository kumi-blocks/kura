package domain

import "context"

type HolderUnitOfWork interface {
	RunInTx(ctx context.Context, fn func(ctx context.Context) error) error
}

type HolderEvent struct {
	AggregateID string
	Version     int64
	Verb        string
	Holder      Holder
}

type HolderEventRecorder interface {
	RecordEvent(ctx context.Context, event HolderEvent) error
}
