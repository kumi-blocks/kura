package domain

import (
	"context"
	"time"

	"github.com/kumi-labs/kumi-core/go/ids"
	"github.com/kumi-labs/kumi-core/go/page"
)

const AggregateLedger = "ledger"

type Ledger struct {
	ID        ids.UUID
	Name      string
	Metadata  map[string]string
	Version   int64
	CreatedAt time.Time
}

type LedgerRepository interface {
	CreateLedger(ctx context.Context, ledger Ledger) (Ledger, error)
	GetLedger(ctx context.Context, id ids.UUID) (Ledger, error)
	ListLedgers(ctx context.Context, req page.Request) ([]Ledger, error)
}
