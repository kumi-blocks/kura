package domain

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/catalog/catalogapi"
)

const (
	AggregateFeePackage = "fee_package"
	FullBasisPoints     = 10000
	maxFees             = 20
	maxTiers            = 20
	maxExemptIDs        = 100
	MaxFreePerMonth     = 1_000_000
	DefaultBalanceKey   = catalogapi.DefaultBalanceKey
)

type FeePackageStatus string

const (
	FeePackageActive   FeePackageStatus = "active"
	FeePackageInactive FeePackageStatus = "inactive"
)

type FeeAccount struct {
	AccountID    ids.UUID
	AccountParam string
	BalanceKey   string
}

type FeeTier struct {
	FromAmount  int64
	Fixed       int64
	BasisPoints int64
}

type Fee struct {
	Name    string
	Asset   string
	Debit   FeeAccount
	Credit  FeeAccount
	Tiers   []FeeTier
	Minimum int64
	Maximum int64
}

type Exemptions struct {
	AccountIDs   []ids.UUID
	HolderIDs    []ids.UUID
	FreePerMonth int64
}

type FeePackage struct {
	ID          ids.UUID
	LedgerID    ids.UUID
	RouteCode   string
	Version     int64
	Status      FeePackageStatus
	Description string
	Fees        []Fee
	Exemptions  Exemptions
	Metadata    map[string]string
	CreatedAt   time.Time
}

type FeePackageDraft struct {
	Description string
	Fees        []Fee
	Exemptions  Exemptions
	Metadata    map[string]string
}

func NewFeePackage(id, ledgerID ids.UUID, routeCode string, draft FeePackageDraft) FeePackage {
	return FeePackage{
		ID:          id,
		LedgerID:    ledgerID,
		RouteCode:   routeCode,
		Version:     1,
		Status:      FeePackageActive,
		Description: draft.Description,
		Fees:        draft.Fees,
		Exemptions:  draft.Exemptions,
		Metadata:    draft.Metadata,
	}
}

func (p FeePackage) PublishVersion(id ids.UUID, draft FeePackageDraft) FeePackage {
	next := NewFeePackage(id, p.LedgerID, p.RouteCode, draft)
	next.Version = p.Version + 1
	return next
}

func (p FeePackage) Deactivate(id ids.UUID) (FeePackage, bool) {
	if p.Status == FeePackageInactive {
		return p, false
	}
	next := p
	next.ID = id
	next.Version = p.Version + 1
	next.Status = FeePackageInactive
	next.CreatedAt = time.Time{}
	return next, true
}

func (p FeePackage) BuildAggregateID() string {
	return p.LedgerID.String() + "/" + p.RouteCode
}

func (p FeePackage) Validate() error {
	var problems []errs.FieldError
	addProblem := func(field, message string) {
		problems = append(problems, errs.FieldError{Field: field, Code: errs.InvalidField.Code, Message: message})
	}
	if n := len(p.Fees); n < 1 || n > maxFees {
		addProblem("fees", fmt.Sprintf("must have between 1 and %d items", maxFees))
	}
	seen := make(map[string]bool, len(p.Fees))
	for i, fee := range p.Fees {
		field := fmt.Sprintf("fees[%d]", i)
		if seen[fee.Name] {
			addProblem(field+".name", "must be unique in the package")
		}
		seen[fee.Name] = true
		for _, problem := range fee.listProblems() {
			addProblem(field+problem.field, problem.message)
		}
	}
	if len(p.Exemptions.AccountIDs) > maxExemptIDs {
		addProblem("exemptions.account_ids", fmt.Sprintf("must have at most %d items", maxExemptIDs))
	}
	if len(p.Exemptions.HolderIDs) > maxExemptIDs {
		addProblem("exemptions.holder_ids", fmt.Sprintf("must have at most %d items", maxExemptIDs))
	}
	if p.Exemptions.FreePerMonth < 0 || p.Exemptions.FreePerMonth > MaxFreePerMonth {
		addProblem("exemptions.free_per_month", fmt.Sprintf("must be between 0 and %d", MaxFreePerMonth))
	}
	if len(problems) > 0 {
		return errs.New(errs.ValidationFailed, "the fee package has invalid fields").WithFields(problems...)
	}
	return nil
}

type feeProblem struct {
	field   string
	message string
}

func (f Fee) listProblems() []feeProblem {
	var problems []feeProblem
	for side, account := range map[string]FeeAccount{".debit": f.Debit, ".credit": f.Credit} {
		if account.AccountID.IsNil() == (account.AccountParam == "") {
			problems = append(problems, feeProblem{side, "must have exactly one of account_id and account_param"})
		}
	}
	problems = append(problems, f.listTierProblems()...)
	if f.Minimum < 0 || f.Maximum < 0 {
		problems = append(problems, feeProblem{"", "minimum and maximum must not be negative"})
	}
	if f.Minimum > 0 && f.Maximum > 0 && f.Minimum > f.Maximum {
		problems = append(problems, feeProblem{".maximum", "must not be below minimum"})
	}
	slices.SortFunc(problems, func(a, b feeProblem) int { return cmp.Compare(a.field, b.field) })
	return problems
}

func (f Fee) listTierProblems() []feeProblem {
	var problems []feeProblem
	if n := len(f.Tiers); n < 1 || n > maxTiers {
		problems = append(problems, feeProblem{".tiers", fmt.Sprintf("must have between 1 and %d items", maxTiers)})
	}
	for i, tier := range f.Tiers {
		field := fmt.Sprintf(".tiers[%d]", i)
		switch {
		case i == 0 && tier.FromAmount != 0:
			problems = append(problems, feeProblem{field + ".from_amount", "the first tier must start at 0"})
		case i > 0 && tier.FromAmount <= f.Tiers[i-1].FromAmount:
			problems = append(problems, feeProblem{field + ".from_amount", "must be greater than the previous tier's"})
		}
		if tier.Fixed < 0 {
			problems = append(problems, feeProblem{field + ".fixed", "must not be negative"})
		}
		if tier.BasisPoints < 0 || tier.BasisPoints > FullBasisPoints {
			problems = append(problems, feeProblem{field + ".basis_points", "must be between 0 and 10000"})
		}
	}
	return problems
}

func (p FeePackage) CheckRoute(route catalogapi.Route) error {
	params := route.ListAccountParams()
	for i, fee := range p.Fees {
		for side, account := range map[string]FeeAccount{"debit": fee.Debit, "credit": fee.Credit} {
			if account.AccountParam != "" && !slices.Contains(params, account.AccountParam) {
				return errs.Newf(ErrFeePackageMismatch, "fees[%d].%s: route %s version %d has no account parameter %s.",
					i, side, route.Code, route.Version, account.AccountParam)
			}
		}
	}
	return nil
}

func (p FeePackage) ListFixedAccountIDs() []ids.UUID {
	var accountIDs []ids.UUID
	for _, fee := range p.Fees {
		for _, account := range []FeeAccount{fee.Debit, fee.Credit} {
			if !account.AccountID.IsNil() {
				accountIDs = append(accountIDs, account.AccountID)
			}
		}
	}
	return sortUnique(accountIDs)
}

func (p FeePackage) ListAssets() []string {
	assets := make([]string, 0, len(p.Fees))
	for _, fee := range p.Fees {
		assets = append(assets, fee.Asset)
	}
	slices.Sort(assets)
	return slices.Compact(assets)
}

func sortUnique(accountIDs []ids.UUID) []ids.UUID {
	slices.SortFunc(accountIDs, func(a, b ids.UUID) int { return slices.Compare(a[:], b[:]) })
	return slices.Compact(accountIDs)
}
