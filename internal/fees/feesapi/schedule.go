package feesapi

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/fees/domain"
)

var (
	ErrFeePackageMismatch = domain.ErrFeePackageMismatch
	ErrFeeOverflow        = domain.ErrFeeOverflow
)

type LegDirection = domain.LegDirection

const (
	LegDebit  = domain.LegDebit
	LegCredit = domain.LegCredit
)

// Charge is a posting by route as the fee package sees it: the call amount and accounts.
type Charge struct {
	LedgerID  ids.UUID
	RouteCode string
	Amount    int64
	Accounts  map[string]ids.UUID
	At        time.Time
}

type Leg struct {
	AccountID  ids.UUID
	Direction  LegDirection
	Amount     int64
	Asset      string
	BalanceKey string
}

// Assessment holds the fee legs of a charge, debit then credit for each fee; Version is 0 when
// the route has no active fee package.
type Assessment struct {
	Version int64
	Legs    []Leg
}

// Schedule prices the fees of a posting inside the caller's transaction. AssessFees and
// ChargeFees run the same calculation; ChargeFees also consumes the free postings of the month.
type Schedule interface {
	AssessFees(ctx context.Context, tx pgx.Tx, charge Charge) (Assessment, error)
	ChargeFees(ctx context.Context, tx pgx.Tx, charge Charge) (Assessment, error)
}
