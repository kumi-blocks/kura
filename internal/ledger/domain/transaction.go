package domain

import (
	"context"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/money"

	"github.com/kumi-blocks/kura/internal/catalog/catalogapi"
	"github.com/kumi-blocks/kura/internal/fees/feesapi"
)

type TransactionType string

const (
	TransactionTypePosting    TransactionType = "posting"
	TransactionTypeHold       TransactionType = "hold"
	TransactionTypeHoldCommit TransactionType = "hold_commit"
	TransactionTypeHoldCancel TransactionType = "hold_cancel"
	TransactionTypeReversal   TransactionType = "reversal"
	TransactionTypeNoted      TransactionType = "noted"
)

type EntryKind string

const (
	EntryKindPrincipal EntryKind = "principal"
	EntryKindFee       EntryKind = "fee"
)

type Transaction struct {
	ID                     ids.UUID
	LedgerID               ids.UUID
	Type                   TransactionType
	ExternalID             string
	Description            string
	RouteCode              string
	RouteVersion           int64
	HoldID                 ids.UUID
	GroupID                ids.UUID
	ReversalOf             ids.UUID
	ReversedBy             ids.UUID
	Reversals              []ids.UUID
	ScheduledTransactionID ids.UUID
	Metadata               map[string]string
	Entries                []Entry
	BalanceChanges         []BalanceChange
	Version                int64
	CreatedAt              time.Time
}

type Entry struct {
	ID             ids.UUID
	Seq            int
	AccountID      ids.UUID
	Kind           EntryKind
	Direction      Direction
	Amount         int64
	Asset          money.Asset
	BalanceKey     string
	BalanceBefore  int64
	BalanceAfter   int64
	OnHoldBefore   int64
	OnHoldAfter    int64
	Version        int64
	ReversedAmount int64
}

type BalanceChange struct {
	Ref          BalanceRef
	Posted       int64
	OnHoldBefore int64
	OnHoldAfter  int64
	Version      int64
}

type IdempotencyKey struct {
	Operation   string
	Key         string
	RequestHash [32]byte
}

type StoredResponse struct {
	RequestHash [32]byte
	Status      int
	Body        []byte
}

type PostingStore interface {
	RunInTx(ctx context.Context, fn func(ctx context.Context, tx PostingTx) error) error
}

type PostingTx interface {
	ClaimIdempotencyKey(ctx context.Context, key IdempotencyKey) (*StoredResponse, error)
	SaveIdempotencyResponse(ctx context.Context, key IdempotencyKey, response StoredResponse) error
	RunInSavepoint(ctx context.Context, fn func(ctx context.Context) error) error
	CheckLedgerExists(ctx context.Context, ledgerID ids.UUID) error
	CheckAssetsExist(ctx context.Context, assets []money.Asset) error
	LoadPostingAccounts(ctx context.Context, ledgerID ids.UUID, accountIDs []ids.UUID) (map[ids.UUID]PostingAccount, error)
	LoadRoute(ctx context.Context, ledgerID ids.UUID, code string, version int64) (catalogapi.Route, error)
	AssessFees(ctx context.Context, charge feesapi.Charge) (feesapi.Assessment, error)
	ChargeFees(ctx context.Context, charge feesapi.Charge) (feesapi.Assessment, error)
	LockBalances(ctx context.Context, refs []BalanceRef) ([]Balance, error)
	SaveTransaction(ctx context.Context, transaction Transaction, balances []Balance) error
	PublishTransactionCreated(ctx context.Context, transaction Transaction) error
	LockHold(ctx context.Context, holdID ids.UUID) (Hold, error)
	LockNextExpiredHold(ctx context.Context, now time.Time, skip []ids.UUID) (Hold, bool, error)
	ReadOldestExpiry(ctx context.Context, now time.Time) (*time.Time, error)
	InsertHold(ctx context.Context, hold Hold) error
	UpdateHold(ctx context.Context, hold Hold) error
	PublishHoldEvent(ctx context.Context, hold Hold) error
	LockReversal(ctx context.Context, transactionID ids.UUID) error
	LoadTransaction(ctx context.Context, transactionID ids.UUID) (Transaction, error)
	PublishTransactionReversed(ctx context.Context, original Transaction) error
	InsertScheduledTransaction(ctx context.Context, scheduled ScheduledTransaction) error
	LockScheduledTransaction(ctx context.Context, id ids.UUID) (ScheduledTransaction, error)
	LockNextDueScheduledTransaction(ctx context.Context, now time.Time, skip []ids.UUID) (ScheduledTransaction, bool, error)
	ReadOldestDueExecution(ctx context.Context, now time.Time) (*time.Time, error)
	UpdateScheduledTransaction(ctx context.Context, scheduled ScheduledTransaction) error
	PublishScheduledTransactionEvent(ctx context.Context, scheduled ScheduledTransaction) error
}
