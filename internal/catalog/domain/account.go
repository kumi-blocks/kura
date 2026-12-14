package domain

import (
	"context"
	"time"

	"github.com/kumi-labs/kumi-core/go/errs"
	"github.com/kumi-labs/kumi-core/go/ids"
	"github.com/kumi-labs/kumi-core/go/page"
)

const AggregateAccount = "account"

type NormalSide string

const (
	NormalSideDebit  NormalSide = "debit"
	NormalSideCredit NormalSide = "credit"
)

type AccountStatus string

const (
	AccountStatusActive  AccountStatus = "active"
	AccountStatusBlocked AccountStatus = "blocked"
	AccountStatusClosed  AccountStatus = "closed"
)

type Account struct {
	ID             ids.UUID
	LedgerID       ids.UUID
	HolderID       *ids.UUID
	ExternalID     *string
	Alias          string
	Name           string
	NormalSide     NormalSide
	Status         AccountStatus
	AllowOverdraft bool
	Metadata       map[string]string
	Version        int64
	CreatedAt      time.Time
}

type AccountFilter struct {
	LedgerID   *ids.UUID
	ExternalID *string
	Alias      *string
	HolderID   *ids.UUID
}

type AccountChanges struct {
	Name     *string
	Status   *AccountStatus
	HolderID *ids.UUID
	Metadata map[string]string
}

type AccountHoldings struct {
	NonZeroBalances int
	PendingHolds    int
}

func (h AccountHoldings) IsEmpty() bool {
	return h.NonZeroBalances == 0 && h.PendingHolds == 0
}

type AccountRepository interface {
	CreateAccount(ctx context.Context, account Account) (Account, error)
	GetAccount(ctx context.Context, id ids.UUID) (Account, error)
	LockAccount(ctx context.Context, id ids.UUID) (Account, error)
	ListAccounts(ctx context.Context, filter AccountFilter, req page.Request) ([]Account, error)
	UpdateAccount(ctx context.Context, account Account) (Account, error)
}

// HolderRegistry answers whether a holder exists; a missing one is a not found error.
type HolderRegistry interface {
	CheckHolderExists(ctx context.Context, id ids.UUID) error
}

type AccountHoldingsReader interface {
	LockAccountHoldings(ctx context.Context, accountID ids.UUID) (AccountHoldings, error)
}

func (s AccountStatus) CanChangeTo(next AccountStatus) bool {
	if s == AccountStatusClosed {
		return false
	}
	return next == AccountStatusActive || next == AccountStatusBlocked || next == AccountStatusClosed
}

func (a Account) ApplyChanges(changes AccountChanges) (Account, bool, error) {
	updated := a
	if changes.Status != nil {
		if a.Status == AccountStatusClosed {
			return a, false, errs.Newf(ErrInvalidAccountStatusTransition, "account %s is closed", a.ID)
		}
		if !a.Status.CanChangeTo(*changes.Status) {
			return a, false, errs.Newf(ErrInvalidAccountStatusTransition, "account %s cannot change from %s to %s", a.ID, a.Status, *changes.Status)
		}
		updated.Status = *changes.Status
	}
	if changes.Name != nil {
		updated.Name = *changes.Name
	}
	if changes.HolderID != nil {
		holderID := *changes.HolderID
		updated.HolderID = &holderID
	}
	if changes.Metadata != nil {
		updated.Metadata = changes.Metadata
	}
	return updated, !updated.equals(a), nil
}

func (a Account) equals(other Account) bool {
	if a.Name != other.Name || a.Status != other.Status || len(a.Metadata) != len(other.Metadata) {
		return false
	}
	if (a.HolderID == nil) != (other.HolderID == nil) || (a.HolderID != nil && *a.HolderID != *other.HolderID) {
		return false
	}
	for key, value := range a.Metadata {
		if other.Metadata[key] != value {
			return false
		}
	}
	return true
}
