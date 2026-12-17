package apitypes

const (
	AccountStatusActive  AccountStatus = "active"
	AccountStatusBlocked AccountStatus = "blocked"
	AccountStatusClosed  AccountStatus = "closed"
)

func (e AccountStatus) Valid() bool {
	switch e {
	case AccountStatusActive:
		return true
	case AccountStatusBlocked:
		return true
	case AccountStatusClosed:
		return true
	default:
		return false
	}
}

const (
	EntriesMatchOperations      DailyCloseCheck = "entries_match_operations"
	OpeningMatchesPreviousClose DailyCloseCheck = "opening_matches_previous_close"
	VersionChain                DailyCloseCheck = "version_chain"
	ZeroSum                     DailyCloseCheck = "zero_sum"
)

func (e DailyCloseCheck) Valid() bool {
	switch e {
	case EntriesMatchOperations:
		return true
	case OpeningMatchesPreviousClose:
		return true
	case VersionChain:
		return true
	case ZeroSum:
		return true
	default:
		return false
	}
}

const (
	Balanced   DailyCloseStatus = "balanced"
	Unbalanced DailyCloseStatus = "unbalanced"
)

func (e DailyCloseStatus) Valid() bool {
	switch e {
	case Balanced:
		return true
	case Unbalanced:
		return true
	default:
		return false
	}
}

const (
	DirectionCredit Direction = "credit"
	DirectionDebit  Direction = "debit"
)

func (e Direction) Valid() bool {
	switch e {
	case DirectionCredit:
		return true
	case DirectionDebit:
		return true
	default:
		return false
	}
}

const (
	EntryKindFee       EntryKind = "fee"
	EntryKindPrincipal EntryKind = "principal"
)

func (e EntryKind) Valid() bool {
	switch e {
	case EntryKindFee:
		return true
	case EntryKindPrincipal:
		return true
	default:
		return false
	}
}

const (
	FeePackageStatusActive   FeePackageStatus = "active"
	FeePackageStatusInactive FeePackageStatus = "inactive"
)

func (e FeePackageStatus) Valid() bool {
	switch e {
	case FeePackageStatusActive:
		return true
	case FeePackageStatusInactive:
		return true
	default:
		return false
	}
}

const (
	Expired   HoldCancelReason = "expired"
	Requested HoldCancelReason = "requested"
)

func (e HoldCancelReason) Valid() bool {
	switch e {
	case Expired:
		return true
	case Requested:
		return true
	default:
		return false
	}
}

const (
	HoldStatusCanceled  HoldStatus = "canceled"
	HoldStatusCommitted HoldStatus = "committed"
	HoldStatusPending   HoldStatus = "pending"
)

func (e HoldStatus) Valid() bool {
	switch e {
	case HoldStatusCanceled:
		return true
	case HoldStatusCommitted:
		return true
	case HoldStatusPending:
		return true
	default:
		return false
	}
}

const (
	HolderStatusActive   HolderStatus = "active"
	HolderStatusInactive HolderStatus = "inactive"
)

func (e HolderStatus) Valid() bool {
	switch e {
	case HolderStatusActive:
		return true
	case HolderStatusInactive:
		return true
	default:
		return false
	}
}

const (
	Company    HolderType = "company"
	Individual HolderType = "individual"
)

func (e HolderType) Valid() bool {
	switch e {
	case Company:
		return true
	case Individual:
		return true
	default:
		return false
	}
}

const (
	NormalSideCredit NormalSide = "credit"
	NormalSideDebit  NormalSide = "debit"
)

func (e NormalSide) Valid() bool {
	switch e {
	case NormalSideCredit:
		return true
	case NormalSideDebit:
		return true
	default:
		return false
	}
}

const (
	RouteAmountSourceAmount RouteAmountSource = "amount"
	RouteAmountSourceFixed  RouteAmountSource = "fixed"
	RouteAmountSourceShare  RouteAmountSource = "share"
)

func (e RouteAmountSource) Valid() bool {
	switch e {
	case RouteAmountSourceAmount:
		return true
	case RouteAmountSourceFixed:
		return true
	case RouteAmountSourceShare:
		return true
	default:
		return false
	}
}

const (
	RouteStatusActive   RouteStatus = "active"
	RouteStatusInactive RouteStatus = "inactive"
)

func (e RouteStatus) Valid() bool {
	switch e {
	case RouteStatusActive:
		return true
	case RouteStatusInactive:
		return true
	default:
		return false
	}
}

const (
	ScheduledTransactionStatusCanceled  ScheduledTransactionStatus = "canceled"
	ScheduledTransactionStatusFailed    ScheduledTransactionStatus = "failed"
	ScheduledTransactionStatusPosted    ScheduledTransactionStatus = "posted"
	ScheduledTransactionStatusScheduled ScheduledTransactionStatus = "scheduled"
)

func (e ScheduledTransactionStatus) Valid() bool {
	switch e {
	case ScheduledTransactionStatusCanceled:
		return true
	case ScheduledTransactionStatusFailed:
		return true
	case ScheduledTransactionStatusPosted:
		return true
	case ScheduledTransactionStatusScheduled:
		return true
	default:
		return false
	}
}

const (
	HoldCommit TransactionType = "hold_commit"
	Noted      TransactionType = "noted"
	Posting    TransactionType = "posting"
	Reversal   TransactionType = "reversal"
)

func (e TransactionType) Valid() bool {
	switch e {
	case HoldCommit:
		return true
	case Noted:
		return true
	case Posting:
		return true
	case Reversal:
		return true
	default:
		return false
	}
}
