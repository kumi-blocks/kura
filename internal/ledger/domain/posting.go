package domain

import (
	"cmp"
	"fmt"
	"math"
	"slices"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/money"

	"github.com/kumi-blocks/kura/internal/catalog/catalogapi"
)

const DefaultBalanceKey = catalogapi.DefaultBalanceKey

type Direction string

const (
	DirectionDebit  Direction = "debit"
	DirectionCredit Direction = "credit"
)

func (d Direction) Opposite() Direction {
	if d == DirectionDebit {
		return DirectionCredit
	}
	return DirectionDebit
}

type Leg struct {
	AccountID  ids.UUID
	Kind       EntryKind
	Direction  Direction
	Amount     int64
	Asset      money.Asset
	BalanceKey string
}

func (l Leg) ReadKind() EntryKind {
	if l.Kind == "" {
		return EntryKindPrincipal
	}
	return l.Kind
}

func (l Leg) Ref() BalanceRef {
	return BalanceRef{AccountID: l.AccountID, Asset: l.Asset, Key: l.BalanceKey}
}

type Posting struct {
	LedgerID     ids.UUID
	GroupID      ids.UUID
	Noted        bool
	ExternalID   string
	Description  string
	RouteCode    string
	RouteVersion int64
	FeeVersion   int64
	Route        *RouteCall
	Metadata     map[string]string
	Legs         []Leg
}

type BalanceRef struct {
	AccountID ids.UUID
	Asset     money.Asset
	Key       string
}

func CompareBalanceRefs(a, b BalanceRef) int {
	if c := slices.Compare(a.AccountID[:], b.AccountID[:]); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Asset, b.Asset); c != 0 {
		return c
	}
	return cmp.Compare(a.Key, b.Key)
}

func (p Posting) Validate() error {
	if len(p.Legs) < 2 {
		return errs.New(errs.ValidationFailed, "a transaction needs at least two legs")
	}
	if p.RouteCode != "" && p.RouteVersion == 0 {
		return errs.Newf(ErrUnknownRoute, "route %q cannot be used here.", p.RouteCode)
	}
	debits := map[money.Asset]int64{}
	credits := map[money.Asset]int64{}
	var assets []money.Asset
	for i, leg := range p.Legs {
		if leg.Amount <= 0 {
			return errs.New(errs.ValidationFailed, "amount must be positive").
				WithFields(errs.FieldError{Field: fmt.Sprintf("legs[%d].amount", i), Code: errs.InvalidField.Code})
		}
		if _, seen := debits[leg.Asset]; !seen {
			assets = append(assets, leg.Asset)
			debits[leg.Asset], credits[leg.Asset] = 0, 0
		}
		sums := credits
		if leg.Direction == DirectionDebit {
			sums = debits
		}
		if sums[leg.Asset] > math.MaxInt64-leg.Amount {
			return errs.Newf(ErrAmountOverflow, "the %s legs overflow a 64-bit amount", leg.Asset)
		}
		sums[leg.Asset] += leg.Amount
	}
	for _, asset := range assets {
		if debits[asset] != credits[asset] {
			return errs.Newf(ErrUnbalancedTransaction, "%s debits are %d and credits are %d.", asset, debits[asset], credits[asset])
		}
	}
	return nil
}

func (p Posting) ListBalanceRefs() []BalanceRef {
	refs := make([]BalanceRef, 0, len(p.Legs))
	for _, leg := range p.Legs {
		refs = append(refs, leg.Ref())
	}
	slices.SortFunc(refs, CompareBalanceRefs)
	return slices.Compact(refs)
}

func (p Posting) ListAccountIDs() []ids.UUID {
	accountIDs := make([]ids.UUID, 0, len(p.Legs))
	for _, leg := range p.Legs {
		accountIDs = append(accountIDs, leg.AccountID)
	}
	slices.SortFunc(accountIDs, func(a, b ids.UUID) int { return slices.Compare(a[:], b[:]) })
	return slices.Compact(accountIDs)
}

func (p Posting) ListAssets() []money.Asset {
	assets := make([]money.Asset, 0, len(p.Legs))
	for _, leg := range p.Legs {
		assets = append(assets, leg.Asset)
	}
	slices.Sort(assets)
	return slices.Compact(assets)
}

type PostingAccountStatus string

const (
	PostingAccountActive  PostingAccountStatus = "active"
	PostingAccountBlocked PostingAccountStatus = "blocked"
	PostingAccountClosed  PostingAccountStatus = "closed"
)

type PostingAccount struct {
	ID             ids.UUID
	NormalSide     Direction
	Status         PostingAccountStatus
	AllowOverdraft bool
}

func (a PostingAccount) CheckOpen() error {
	switch a.Status {
	case PostingAccountActive:
		return nil
	case PostingAccountBlocked:
		return errs.Newf(catalogapi.ErrAccountBlocked, "account %s is blocked.", a.ID)
	case PostingAccountClosed:
		return errs.Newf(catalogapi.ErrAccountClosed, "account %s is closed.", a.ID)
	default:
		return fmt.Errorf("account %s has unknown status %q", a.ID, a.Status)
	}
}

type Balance struct {
	Ref            BalanceRef
	Posted         int64
	OnHold         int64
	Version        int64
	OverdraftLimit *int64
}

func (b Balance) Available() (int64, error) {
	if b.OnHold > 0 && b.Posted < math.MinInt64+b.OnHold {
		return 0, errs.Newf(ErrAmountOverflow, "available balance of %s overflows a 64-bit amount", b.Ref.Asset)
	}
	return b.Posted - b.OnHold, nil
}

func (b Balance) CheckFloor(account PostingAccount, before Balance) error {
	available, err := b.Available()
	if err != nil {
		return err
	}
	previous, err := before.Available()
	if err != nil {
		return err
	}
	if available >= previous {
		return nil
	}
	floor := int64(0)
	switch {
	case account.AllowOverdraft && b.OverdraftLimit == nil:
		return nil
	case account.AllowOverdraft:
		floor = -*b.OverdraftLimit
	}
	if available >= floor {
		return nil
	}
	return errs.Newf(ErrInsufficientFunds, "Account has %d available, %d requested.", previous-floor, previous-available)
}

func (b Balance) ShiftOnHold(delta int64) (Balance, error) {
	if delta > 0 && b.OnHold > math.MaxInt64-delta {
		return Balance{}, errs.Newf(ErrAmountOverflow, "amount on hold of %s overflows a 64-bit amount", b.Ref.Asset)
	}
	if b.OnHold+delta < 0 {
		return Balance{}, fmt.Errorf("balance %v has %d on hold, cannot release %d", b.Ref, b.OnHold, -delta)
	}
	b.OnHold += delta
	return b, nil
}

func ApplyLeg(balance Balance, account PostingAccount, leg Leg) (Balance, error) {
	delta := leg.Amount
	if leg.Direction != account.NormalSide {
		delta = -leg.Amount
	}
	if (delta > 0 && balance.Posted > math.MaxInt64-delta) || (delta < 0 && balance.Posted < math.MinInt64-delta) {
		return Balance{}, errs.Newf(ErrAmountOverflow, "balance of account %s in %s overflows a 64-bit amount", leg.AccountID, leg.Asset)
	}
	balance.Posted += delta
	balance.Version++
	return balance, nil
}
