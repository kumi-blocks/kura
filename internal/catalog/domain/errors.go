package domain

import (
	"github.com/kumi-blocks/kura/internal/errcodes"
)

var (
	ErrUnknownLedger                   = errcodes.UnknownLedger
	ErrUnknownAsset                    = errcodes.UnknownAsset
	ErrUnknownAccount                  = errcodes.UnknownAccount
	ErrAccountBlocked                  = errcodes.AccountBlocked
	ErrAccountClosed                   = errcodes.AccountClosed
	ErrInvalidAccountStatusTransition  = errcodes.InvalidAccountStatusTransition
	ErrAccountHasPendingBalanceOrHolds = errcodes.AccountHasPendingBalanceOrHolds
	ErrUnknownRoute                    = errcodes.UnknownRoute
	ErrRouteMismatch                   = errcodes.RouteMismatch
	ErrRouteInactive                   = errcodes.RouteInactive
	ErrUnbalancedRoute                 = errcodes.UnbalancedRoute
	ErrAlreadyExists                   = errcodes.AlreadyExists
)
