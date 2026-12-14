package domain

import (
	"context"
	"time"

	"github.com/kumi-labs/kumi-core/go/ids"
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
}
