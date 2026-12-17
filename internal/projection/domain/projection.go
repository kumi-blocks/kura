package domain

import (
	"context"
	"encoding/json"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/page"
)

const (
	DefaultBalanceKey      = "default"
	BalanceCursorSeparator = " "
)

type BalanceRef struct {
	AccountID  ids.UUID
	Asset      string
	BalanceKey string
}

// BalanceChange is one effect of an event on one balance at one version. The same version may get
// several changes (a hold commit moves posted through its transaction and on_hold through its hold).
type BalanceChange struct {
	BalanceRef
	Version     int64
	SourceID    ids.UUID
	PostedAfter *int64
	OnHoldDelta int64
	ChangedAt   time.Time
}

type StatementEntry struct {
	BalanceRef
	Version        int64
	EntryID        ids.UUID
	TransactionID  ids.UUID
	Kind           string
	Direction      string
	Amount         int64
	BalanceBefore  int64
	BalanceAfter   int64
	Description    string
	GroupID        ids.UUID
	ReversalOf     ids.UUID
	ReversedBy     ids.UUID
	ReversedAmount int64
	CreatedAt      time.Time
}

type Transaction struct {
	ID        ids.UUID
	Version   int64
	CreatedAt time.Time
	Body      json.RawMessage
}

type TransactionFilter struct {
	LedgerID   *ids.UUID
	ExternalID *string
}

type Hold struct {
	ID         ids.UUID
	Version    int64
	AccountID  ids.UUID
	Status     string
	ExternalID *string
	CreatedAt  time.Time
	Body       json.RawMessage
}

type HoldFilter struct {
	AccountID  *ids.UUID
	Status     *string
	ExternalID *string
}

type OverdraftLimit struct {
	BalanceRef
	Limit   *int64
	Version int64
}

type Balance struct {
	BalanceRef
	Posted         int64
	OnHold         int64
	OverdraftLimit *int64
	Version        int64
	UpdatedAt      time.Time
}

func (b Balance) Available() int64 {
	return b.Posted - b.OnHold
}

func BuildBalanceCursorKey(b Balance) string {
	return b.Asset + BalanceCursorSeparator + b.BalanceKey
}

type StatementFilter struct {
	BalanceRef
	From *time.Time
	To   *time.Time
}

type Projector interface {
	CatalogProjector
	ScheduledTransactionProjector
	DailyCloseProjector
	SaveTransaction(ctx context.Context, transaction Transaction) error
	SaveHold(ctx context.Context, hold Hold) error
	AddStatementEntries(ctx context.Context, entries []StatementEntry) error
	ApplyBalanceChanges(ctx context.Context, changes []BalanceChange) error
	SetOverdraftLimit(ctx context.Context, limit OverdraftLimit) error
}

type ReadModel interface {
	GetTransaction(ctx context.Context, id ids.UUID) (Transaction, error)
	ListTransactions(ctx context.Context, filter TransactionFilter, req page.Request) ([]Transaction, error)
	GetHold(ctx context.Context, id ids.UUID) (Hold, error)
	ListHolds(ctx context.Context, filter HoldFilter, req page.Request) ([]Hold, error)
	GetBalance(ctx context.Context, ref BalanceRef, at *time.Time) (Balance, error)
	ListBalances(ctx context.Context, accountID ids.UUID, at *time.Time, req page.Request) ([]Balance, error)
	ListStatement(ctx context.Context, filter StatementFilter, req page.Request) ([]StatementEntry, error)
}
