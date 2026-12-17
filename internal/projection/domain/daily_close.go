package domain

import (
	"context"
	"encoding/json"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/page"
)

// DailyClose is the summary of the close of one day of a ledger. Parts is how many balances events it has; the
// close is read only once the summary and all of its parts are projected.
type DailyClose struct {
	LedgerID ids.UUID
	Day      time.Time
	Parts    int64
	Body     json.RawMessage
}

type DailyCloseBalance struct {
	BalanceRef
	Body json.RawMessage
}

// DailyCloseBalancesPart is one balances event of a close: part Part of Parts.
type DailyCloseBalancesPart struct {
	LedgerID ids.UUID
	Day      time.Time
	Part     int64
	Parts    int64
	Balances []DailyCloseBalance
}

type DailyCloseFilter struct {
	LedgerID ids.UUID
	From     *time.Time
	To       *time.Time
}

type DailyCloseBalanceFilter struct {
	LedgerID  ids.UUID
	Day       time.Time
	AccountID *ids.UUID
	Asset     *string
}

func BuildDailyCloseBalanceCursorKey(b DailyCloseBalance) string {
	return b.Asset + BalanceCursorSeparator + b.BalanceKey
}

type DailyCloseProjector interface {
	SaveDailyClose(ctx context.Context, summary DailyClose) error
	SaveDailyCloseBalances(ctx context.Context, part DailyCloseBalancesPart) error
}

type DailyCloseReadModel interface {
	GetDailyClose(ctx context.Context, ledgerID ids.UUID, day time.Time) (DailyClose, error)
	ListDailyCloses(ctx context.Context, filter DailyCloseFilter, req page.Request) ([]DailyClose, error)
	ListDailyCloseBalances(ctx context.Context, filter DailyCloseBalanceFilter, req page.Request) ([]DailyCloseBalance, error)
}
