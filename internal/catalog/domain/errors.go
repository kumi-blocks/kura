package domain

import (
	"github.com/kumi-labs/core-kura/api/gen/go/errcodes"
	"github.com/kumi-labs/kumi-core/go/errs"
)

var (
	ErrUnknownLedger                   = define(errcodes.UnknownLedger)
	ErrUnknownAsset                    = define(errcodes.UnknownAsset)
	ErrUnknownAccount                  = define(errcodes.UnknownAccount)
	ErrAccountBlocked                  = define(errcodes.AccountBlocked)
	ErrAccountClosed                   = define(errcodes.AccountClosed)
	ErrInvalidAccountStatusTransition  = define(errcodes.InvalidAccountStatusTransition)
	ErrAccountHasPendingBalanceOrHolds = define(errcodes.AccountHasPendingBalanceOrHolds)
	ErrUnknownRoute                    = define(errcodes.UnknownRoute)
	ErrRouteMismatch                   = define(errcodes.RouteMismatch)
	ErrRouteInactive                   = define(errcodes.RouteInactive)
	ErrUnbalancedRoute                 = define(errcodes.UnbalancedRoute)
)

func define(d errcodes.Definition) errs.Definition {
	return errs.Define(d.Code, d.Name, d.Status, d.GRPCCode, d.Title)
}
