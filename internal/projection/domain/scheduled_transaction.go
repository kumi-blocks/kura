package domain

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/page"
)

type ScheduledTransaction struct {
	Snapshot
	LedgerID   ids.UUID
	Status     string
	ExternalID *string
}

type ScheduledTransactionFilter struct {
	LedgerID   *ids.UUID
	Status     *string
	ExternalID *string
}

type ScheduledTransactionProjector interface {
	SaveScheduledTransaction(ctx context.Context, scheduled ScheduledTransaction) error
}

type ScheduledTransactionReadModel interface {
	GetScheduledTransaction(ctx context.Context, id ids.UUID) (Snapshot, error)
	ListScheduledTransactions(ctx context.Context, filter ScheduledTransactionFilter, req page.Request) ([]Snapshot, error)
}
