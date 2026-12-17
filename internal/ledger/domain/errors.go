package domain

import (
	"github.com/kumi-blocks/kura/api/gen/go/errcodes"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
)

var (
	ErrInsufficientFunds              = define(errcodes.InsufficientFunds)
	ErrHoldAlreadySettled             = define(errcodes.HoldAlreadySettled)
	ErrUnbalancedTransaction          = define(errcodes.UnbalancedTransaction)
	ErrAssetMismatch                  = define(errcodes.AssetMismatch)
	ErrTransactionAlreadyReversed     = define(errcodes.TransactionAlreadyReversed)
	ErrTransactionNotReversible       = define(errcodes.TransactionNotReversible)
	ErrCommitExceedsHold              = define(errcodes.CommitExceedsHold)
	ErrAmountOverflow                 = define(errcodes.AmountOverflow)
	ErrReversalExceedsOriginal        = define(errcodes.ReversalExceedsOriginal)
	ErrRouteDoesNotConsumeHold        = define(errcodes.RouteDoesNotConsumeHold)
	ErrScheduledTransactionNotPending = define(errcodes.ScheduledTransactionNotPending)
)

func define(d errcodes.Definition) errs.Definition {
	return errs.Define(d.Code, d.Name, d.Status, d.GRPCCode, d.Title)
}
