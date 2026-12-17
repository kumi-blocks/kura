package catalogapi

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/catalog/domain"
)

var (
	ErrUnknownLedger   = domain.ErrUnknownLedger
	ErrUnknownAsset    = domain.ErrUnknownAsset
	ErrUnknownAccount  = domain.ErrUnknownAccount
	ErrAccountBlocked  = domain.ErrAccountBlocked
	ErrAccountClosed   = domain.ErrAccountClosed
	ErrUnknownRoute    = domain.ErrUnknownRoute
	ErrRouteMismatch   = domain.ErrRouteMismatch
	ErrRouteInactive   = domain.ErrRouteInactive
	ErrUnbalancedRoute = domain.ErrUnbalancedRoute
)

type (
	NormalSide        = domain.NormalSide
	AccountStatus     = domain.AccountStatus
	Route             = domain.Route
	RouteLeg          = domain.RouteLeg
	RouteAmount       = domain.RouteAmount
	RouteAmountSource = domain.RouteAmountSource
	LegDirection      = domain.LegDirection
	RouteStatus       = domain.RouteStatus
)

const (
	DefaultBalanceKey    = domain.DefaultBalanceKey
	NormalSideDebit      = domain.NormalSideDebit
	NormalSideCredit     = domain.NormalSideCredit
	AccountStatusActive  = domain.AccountStatusActive
	AccountStatusBlocked = domain.AccountStatusBlocked
	AccountStatusClosed  = domain.AccountStatusClosed
	RouteAmountFromCall  = domain.RouteAmountFromCall
	RouteAmountFixed     = domain.RouteAmountFixed
	RouteAmountShare     = domain.RouteAmountShare
	FullShareBasisPoints = domain.FullShareBasisPoints
)

type PostingAccount struct {
	ID             ids.UUID
	NormalSide     NormalSide
	Status         AccountStatus
	AllowOverdraft bool
	HolderID       *ids.UUID
}

// PostingRules reads what a posting needs from the catalog inside the caller's transaction,
// so the account lock and the balance lock belong to the same commit.
type PostingRules interface {
	CheckLedgerExists(ctx context.Context, tx pgx.Tx, ledgerID ids.UUID) error
	CheckAssetsExist(ctx context.Context, tx pgx.Tx, codes []string) error
	LockPostingAccounts(ctx context.Context, tx pgx.Tx, ledgerID ids.UUID, accountIDs []ids.UUID) (map[ids.UUID]PostingAccount, error)
	LoadRoute(ctx context.Context, tx pgx.Tx, ledgerID ids.UUID, code string, version int64) (Route, error)
}

// LedgerCalendar is what the daily close reads of a ledger: its days are civil days in Timezone from CreatedAt on.
type LedgerCalendar struct {
	ID        ids.UUID
	Timezone  string
	CreatedAt time.Time
}

// ClosingRules reads what the daily close needs from the catalog inside the caller's transaction.
type ClosingRules interface {
	ListLedgerCalendars(ctx context.Context, tx pgx.Tx) ([]LedgerCalendar, error)
	ReadNormalSides(ctx context.Context, tx pgx.Tx, accountIDs []ids.UUID) (map[ids.UUID]NormalSide, error)
}
