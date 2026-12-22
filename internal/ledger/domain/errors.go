package domain

import (
	"github.com/kumi-blocks/kura/internal/errcodes"
)

var (
	ErrInsufficientFunds              = errcodes.InsufficientFunds
	ErrHoldAlreadySettled             = errcodes.HoldAlreadySettled
	ErrUnbalancedTransaction          = errcodes.UnbalancedTransaction
	ErrAssetMismatch                  = errcodes.AssetMismatch
	ErrTransactionAlreadyReversed     = errcodes.TransactionAlreadyReversed
	ErrTransactionNotReversible       = errcodes.TransactionNotReversible
	ErrCommitExceedsHold              = errcodes.CommitExceedsHold
	ErrAmountOverflow                 = errcodes.AmountOverflow
	ErrReversalExceedsOriginal        = errcodes.ReversalExceedsOriginal
	ErrRouteDoesNotConsumeHold        = errcodes.RouteDoesNotConsumeHold
	ErrScheduledTransactionNotPending = errcodes.ScheduledTransactionNotPending
	ErrAlreadyExists                  = errcodes.AlreadyExists
)
