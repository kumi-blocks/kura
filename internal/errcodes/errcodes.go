package errcodes

import "github.com/kumi-blocks/libs/kumi-core/go/errs"

var (
	InsufficientFunds               = errs.Define("KURA-0001", "insufficient_funds", 422, 9, "Insufficient funds")
	AccountBlocked                  = errs.Define("KURA-0002", "account_blocked", 422, 9, "Account blocked")
	HoldAlreadySettled              = errs.Define("KURA-0003", "hold_already_settled", 409, 9, "Hold already settled")
	UnbalancedTransaction           = errs.Define("KURA-0004", "unbalanced_transaction", 422, 3, "Unbalanced transaction")
	AssetMismatch                   = errs.Define("KURA-0005", "asset_mismatch", 422, 3, "Asset mismatch")
	TransactionAlreadyReversed      = errs.Define("KURA-0006", "transaction_already_reversed", 409, 9, "Transaction already reversed")
	TransactionNotReversible        = errs.Define("KURA-0007", "transaction_not_reversible", 422, 9, "Transaction not reversible")
	UnknownAccount                  = errs.Define("KURA-0008", "unknown_account", 422, 9, "Unknown account")
	UnknownAsset                    = errs.Define("KURA-0009", "unknown_asset", 422, 9, "Unknown asset")
	UnknownRoute                    = errs.Define("KURA-0010", "unknown_route", 422, 9, "Unknown route")
	RouteMismatch                   = errs.Define("KURA-0011", "route_mismatch", 422, 3, "Legs do not match the route")
	CommitExceedsHold               = errs.Define("KURA-0012", "commit_exceeds_hold", 422, 3, "Commit exceeds the held amount")
	AmountOverflow                  = errs.Define("KURA-0013", "amount_overflow", 422, 11, "Amount overflow")
	UnknownLedger                   = errs.Define("KURA-0014", "unknown_ledger", 422, 9, "Unknown ledger")
	InvalidAccountStatusTransition  = errs.Define("KURA-0015", "invalid_account_status_transition", 409, 9, "Invalid account status transition")
	AccountClosed                   = errs.Define("KURA-0016", "account_closed", 422, 9, "Account closed")
	AccountHasPendingBalanceOrHolds = errs.Define("KURA-0017", "account_has_pending_balance_or_holds", 422, 9, "Account has a pending balance or holds")
	ReversalExceedsOriginal         = errs.Define("KURA-0018", "reversal_exceeds_original", 422, 9, "Reversal exceeds the original")
	RouteInactive                   = errs.Define("KURA-0019", "route_inactive", 422, 9, "Route inactive")
	UnbalancedRoute                 = errs.Define("KURA-0020", "unbalanced_route", 422, 3, "Unbalanced route")
	UnknownHolder                   = errs.Define("KURA-0021", "unknown_holder", 422, 9, "Unknown holder")
	RouteDoesNotConsumeHold         = errs.Define("KURA-0022", "route_does_not_consume_hold", 422, 3, "Route does not consume the hold")
	FeePackageMismatch              = errs.Define("KURA-0023", "fee_package_mismatch", 422, 3, "Fee package does not match the route")
	ScheduledTransactionNotPending  = errs.Define("KURA-0024", "scheduled_transaction_not_pending", 409, 9, "Scheduled transaction not pending")
	AlreadyExists                   = errs.Define("KURA-0025", "already_exists", 409, 6, "Already exists")
	MinVersionNotReached            = errs.Define("KURA-0026", "min_version_not_reached", 409, 10, "min_version not reached")
)

// ListKura is every KURA code; the contract test fails when no route declares one of them.
func ListKura() []errs.Definition {
	return []errs.Definition{
		InsufficientFunds,
		AccountBlocked,
		HoldAlreadySettled,
		UnbalancedTransaction,
		AssetMismatch,
		TransactionAlreadyReversed,
		TransactionNotReversible,
		UnknownAccount,
		UnknownAsset,
		UnknownRoute,
		RouteMismatch,
		CommitExceedsHold,
		AmountOverflow,
		UnknownLedger,
		InvalidAccountStatusTransition,
		AccountClosed,
		AccountHasPendingBalanceOrHolds,
		ReversalExceedsOriginal,
		RouteInactive,
		UnbalancedRoute,
		UnknownHolder,
		RouteDoesNotConsumeHold,
		FeePackageMismatch,
		ScheduledTransactionNotPending,
		AlreadyExists,
		MinVersionNotReached,
	}
}

// ListCatalog is every code a Kura route can answer besides the chain: the KURA codes and the KUMI codes of
// lookups, idempotency, cursors and the license.
func ListCatalog() []errs.Definition {
	return append(ListKura(),
		errs.NotFound, errs.Conflict, errs.IdempotencyKeyRequired, errs.IdempotencyKeyReused, errs.IdempotencyInProgress,
		errs.InvalidCursor, errs.LicenseExpired,
	)
}
