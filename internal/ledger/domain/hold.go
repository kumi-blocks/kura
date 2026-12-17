package domain

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/money"

	"github.com/kumi-blocks/kura/internal/catalog/catalogapi"
)

type HoldStatus string

const (
	HoldStatusPending   HoldStatus = "pending"
	HoldStatusCommitted HoldStatus = "committed"
	HoldStatusCanceled  HoldStatus = "canceled"
)

type HoldCancelReason string

const (
	HoldCancelRequested HoldCancelReason = "requested"
	HoldCancelExpired   HoldCancelReason = "expired"
)

type HoldRequest struct {
	LedgerID    ids.UUID
	AccountID   ids.UUID
	Asset       money.Asset
	BalanceKey  string
	Amount      int64
	ExternalID  string
	Description string
	Metadata    map[string]string
	ExpiresAt   *time.Time
}

func (r HoldRequest) Ref() BalanceRef {
	return BalanceRef{AccountID: r.AccountID, Asset: r.Asset, Key: r.BalanceKey}
}

func (r HoldRequest) Validate(now time.Time) error {
	if r.Amount <= 0 {
		return errs.New(errs.ValidationFailed, "amount must be positive").
			WithFields(errs.FieldError{Field: "amount", Code: errs.InvalidField.Code})
	}
	if r.ExpiresAt != nil && !r.ExpiresAt.After(now) {
		return errs.New(errs.ValidationFailed, "expires_at must be in the future").
			WithFields(errs.FieldError{Field: "expires_at", Code: errs.InvalidField.Code})
	}
	return nil
}

type Hold struct {
	ID              ids.UUID
	LedgerID        ids.UUID
	AccountID       ids.UUID
	Asset           money.Asset
	BalanceKey      string
	Amount          int64
	CommittedAmount int64
	Status          HoldStatus
	CancelReason    HoldCancelReason
	ExternalID      string
	Description     string
	Metadata        map[string]string
	TransactionID   ids.UUID
	Version         int64
	BalanceVersion  int64
	ExpiresAt       *time.Time
	CreatedAt       time.Time
	SettledAt       *time.Time
}

func (h Hold) Ref() BalanceRef {
	return BalanceRef{AccountID: h.AccountID, Asset: h.Asset, Key: h.BalanceKey}
}

func (h Hold) CheckPending() error {
	if h.Status != HoldStatusPending {
		return errs.Newf(ErrHoldAlreadySettled, "Hold %s is %s.", h.ID, h.Status)
	}
	return nil
}

func (h Hold) IsExpired(now time.Time) bool {
	return h.ExpiresAt != nil && !now.Before(*h.ExpiresAt)
}

func (h Hold) MeasureCommit(account PostingAccount, legs []Leg) (int64, error) {
	decrease := account.NormalSide.Opposite()
	var committed int64
	for i, leg := range legs {
		if leg.Direction != decrease {
			continue
		}
		if leg.Asset != h.Asset {
			return 0, errs.Newf(ErrAssetMismatch, "legs[%d] is in %s and the hold is in %s.", i, leg.Asset, h.Asset)
		}
		if leg.AccountID != h.AccountID || leg.BalanceKey != h.BalanceKey {
			return 0, errs.Newf(errs.ValidationFailed, "every %s leg must be on the held account and balance key", decrease).
				WithFields(errs.FieldError{Field: fmt.Sprintf("legs[%d]", i), Code: errs.InvalidField.Code})
		}
		committed += leg.Amount
	}
	if committed > h.Amount {
		return 0, errs.Newf(ErrCommitExceedsHold, "Commit takes %d and the hold has %d.", committed, h.Amount)
	}
	return committed, nil
}

// Cancel settles the hold as canceled for reason.
func (h Hold) Cancel(reason HoldCancelReason, now time.Time, balanceVersion int64) Hold {
	canceled := h.Settle(HoldStatusCanceled, now, balanceVersion)
	canceled.CancelReason = reason
	return canceled
}

func (h Hold) Settle(status HoldStatus, now time.Time, balanceVersion int64) Hold {
	h.Status = status
	h.SettledAt = &now
	h.Version++
	h.BalanceVersion = balanceVersion
	return h
}

func (h Hold) BindRoute(route catalogapi.Route, account PostingAccount, call RouteCall) (RouteCall, error) {
	if err := route.CheckActive(); err != nil {
		return RouteCall{}, err
	}
	if !slices.Contains(route.ListAssets(), string(h.Asset)) {
		return RouteCall{}, errs.Newf(ErrRouteDoesNotConsumeHold, "route %s posts in %s and the hold is in %s.", route.Code, strings.Join(route.ListAssets(), ", "), h.Asset)
	}
	decrease := catalogapi.LegDirection(account.NormalSide.Opposite())
	bound := call
	bound.Accounts = make(map[string]ids.UUID, len(call.Accounts)+1)
	maps.Copy(bound.Accounts, call.Accounts)
	consumers := 0
	for _, leg := range route.Legs {
		if leg.Direction != decrease || leg.Asset != string(h.Asset) || leg.BalanceKey != h.BalanceKey || leg.Amount.Source != catalogapi.RouteAmountFromCall {
			continue
		}
		accountID := leg.AccountID
		if leg.AccountParam != "" {
			given, ok := call.Accounts[leg.AccountParam]
			if !ok {
				given = h.AccountID
				bound.Accounts[leg.AccountParam] = given
			}
			accountID = given
		}
		if accountID == h.AccountID {
			consumers++
		}
	}
	if consumers == 0 {
		return RouteCall{}, errs.Newf(ErrRouteDoesNotConsumeHold, "route %s has no %s leg that takes the amount from the held %s %s balance.", route.Code, decrease, h.Asset, h.BalanceKey)
	}
	return bound, nil
}

func (h Hold) MeasureRouteCommit(account PostingAccount, legs []Leg) (int64, error) {
	decrease := account.NormalSide.Opposite()
	var committed int64
	for _, leg := range legs {
		if leg.Direction == decrease && leg.Ref() == h.Ref() {
			committed += leg.Amount
		}
	}
	if committed > h.Amount {
		return 0, errs.Newf(ErrCommitExceedsHold, "Commit takes %d and the hold has %d.", committed, h.Amount)
	}
	return committed, nil
}
