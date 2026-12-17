package domain

import (
	"math/big"
	"slices"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

type LegDirection string

const (
	LegDebit  LegDirection = "debit"
	LegCredit LegDirection = "credit"
)

// Payer is what exemptions need to know about a debit account: its holder and how many postings
// by the route it made this month before the one being assessed.
type Payer struct {
	AccountID     ids.UUID
	HolderID      ids.UUID
	UsedThisMonth int64
}

type FeeLeg struct {
	AccountID  ids.UUID
	Direction  LegDirection
	Amount     int64
	Asset      string
	BalanceKey string
}

type Assessment struct {
	Version int64
	Legs    []FeeLeg
	Counted []ids.UUID
}

func StartMonth(at time.Time) time.Time {
	at = at.UTC()
	return time.Date(at.Year(), at.Month(), 1, 0, 0, 0, 0, time.UTC)
}

func (p FeePackage) IsActive() bool {
	return p.Status == FeePackageActive
}

func (p FeePackage) CountsUsage() bool {
	return p.IsActive() && p.Exemptions.FreePerMonth > 0
}

func (p FeePackage) ListDebitAccountIDs(accounts map[string]ids.UUID) ([]ids.UUID, error) {
	debitIDs := make([]ids.UUID, 0, len(p.Fees))
	for i, fee := range p.Fees {
		debitID, err := p.resolveAccount(i, "debit", fee.Debit, accounts)
		if err != nil {
			return nil, err
		}
		debitIDs = append(debitIDs, debitID)
	}
	return sortUnique(debitIDs), nil
}

// Assess prices every fee of the package for a call amount. The same function serves the
// simulation and the posting; only the caller decides whether Counted is recorded.
func (p FeePackage) Assess(amount int64, accounts map[string]ids.UUID, payers map[ids.UUID]Payer) (Assessment, error) {
	if !p.IsActive() {
		return Assessment{}, nil
	}
	assessment := Assessment{Version: p.Version}
	var counted []ids.UUID
	for i, fee := range p.Fees {
		debitID, err := p.resolveAccount(i, "debit", fee.Debit, accounts)
		if err != nil {
			return Assessment{}, err
		}
		creditID, err := p.resolveAccount(i, "credit", fee.Credit, accounts)
		if err != nil {
			return Assessment{}, err
		}
		payer := payers[debitID]
		payer.AccountID = debitID
		if p.Exemptions.Waives(payer) {
			continue
		}
		counted = append(counted, debitID)
		if p.Exemptions.CheckFree(payer) {
			continue
		}
		value, err := fee.ComputeAmount(amount)
		if err != nil {
			return Assessment{}, err
		}
		if value == 0 {
			continue
		}
		assessment.Legs = append(assessment.Legs,
			FeeLeg{AccountID: debitID, Direction: LegDebit, Amount: value, Asset: fee.Asset, BalanceKey: fee.Debit.BalanceKey},
			FeeLeg{AccountID: creditID, Direction: LegCredit, Amount: value, Asset: fee.Asset, BalanceKey: fee.Credit.BalanceKey},
		)
	}
	if p.CountsUsage() {
		assessment.Counted = sortUnique(counted)
	}
	return assessment, nil
}

func (p FeePackage) resolveAccount(i int, side string, account FeeAccount, accounts map[string]ids.UUID) (ids.UUID, error) {
	if account.AccountParam == "" {
		return account.AccountID, nil
	}
	accountID, ok := accounts[account.AccountParam]
	if !ok {
		return ids.Nil, errs.Newf(ErrFeePackageMismatch, "fees[%d].%s of the %s fee package needs the account %s, which the route does not have.",
			i, side, p.RouteCode, account.AccountParam)
	}
	return accountID, nil
}

func (e Exemptions) Waives(payer Payer) bool {
	return slices.Contains(e.AccountIDs, payer.AccountID) || (!payer.HolderID.IsNil() && slices.Contains(e.HolderIDs, payer.HolderID))
}

func (e Exemptions) CheckFree(payer Payer) bool {
	return payer.UsedThisMonth < e.FreePerMonth
}

// ComputeAmount picks the last tier starting at or below amount and returns
// fixed + amount*basis_points/10000, the percentage rounded half up, clamped to [Minimum, Maximum].
func (f Fee) ComputeAmount(amount int64) (int64, error) {
	tier := f.selectTier(amount)
	value := new(big.Int).Mul(big.NewInt(amount), big.NewInt(tier.BasisPoints))
	value.Add(value, big.NewInt(FullBasisPoints/2))
	value.Quo(value, big.NewInt(FullBasisPoints))
	value.Add(value, big.NewInt(tier.Fixed))
	if f.Minimum > 0 && value.Cmp(big.NewInt(f.Minimum)) < 0 {
		value.SetInt64(f.Minimum)
	}
	if f.Maximum > 0 && value.Cmp(big.NewInt(f.Maximum)) > 0 {
		value.SetInt64(f.Maximum)
	}
	if !value.IsInt64() {
		return 0, ErrFeeOverflow
	}
	return value.Int64(), nil
}

func (f Fee) selectTier(amount int64) FeeTier {
	selected := f.Tiers[0]
	for _, tier := range f.Tiers[1:] {
		if tier.FromAmount > amount {
			break
		}
		selected = tier
	}
	return selected
}
