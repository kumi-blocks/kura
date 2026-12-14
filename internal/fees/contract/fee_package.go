package contract

import (
	"strconv"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-labs/kumi-core/go/ids"

	"github.com/kumi-labs/core-kura/internal/fees/domain"
	"github.com/kumi-labs/core-kura/internal/platform/contractkit"
)

func ToFeePackage(p domain.FeePackage) ledgerrest.FeePackage {
	out := ledgerrest.FeePackage{
		Id:        contractkit.ToID(p.ID),
		LedgerId:  contractkit.ToID(p.LedgerID),
		RouteCode: p.RouteCode,
		Version:   p.Version,
		Status:    ledgerrest.FeePackageStatus(p.Status),
		Fees:      make([]ledgerrest.Fee, 0, len(p.Fees)),
		Exemptions: ledgerrest.FeeExemptions{
			AccountIds:   toIDs(p.Exemptions.AccountIDs),
			HolderIds:    toIDs(p.Exemptions.HolderIDs),
			FreePerMonth: &p.Exemptions.FreePerMonth,
		},
		Metadata:  contractkit.ToMetadata(p.Metadata),
		CreatedAt: contractkit.ToTimestamp(p.CreatedAt),
	}
	if p.Description != "" {
		out.Description = &p.Description
	}
	for _, fee := range p.Fees {
		out.Fees = append(out.Fees, toFee(fee))
	}
	return out
}

func toFee(f domain.Fee) ledgerrest.Fee {
	out := ledgerrest.Fee{
		Name:   f.Name,
		Asset:  f.Asset,
		Debit:  toFeeAccount(f.Debit),
		Credit: toFeeAccount(f.Credit),
		Tiers:  make([]ledgerrest.FeeTier, 0, len(f.Tiers)),
	}
	for _, tier := range f.Tiers {
		fixed := strconv.FormatInt(tier.Fixed, 10)
		basisPoints := int32(tier.BasisPoints)
		out.Tiers = append(out.Tiers, ledgerrest.FeeTier{FromAmount: strconv.FormatInt(tier.FromAmount, 10), Fixed: &fixed, BasisPoints: &basisPoints})
	}
	if f.Minimum > 0 {
		minimum := strconv.FormatInt(f.Minimum, 10)
		out.Minimum = &minimum
	}
	if f.Maximum > 0 {
		maximum := strconv.FormatInt(f.Maximum, 10)
		out.Maximum = &maximum
	}
	return out
}

func toFeeAccount(a domain.FeeAccount) ledgerrest.FeeAccount {
	balanceKey := a.BalanceKey
	out := ledgerrest.FeeAccount{BalanceKey: &balanceKey}
	if !a.AccountID.IsNil() {
		accountID := contractkit.ToID(a.AccountID)
		out.AccountId = &accountID
	}
	if a.AccountParam != "" {
		param := a.AccountParam
		out.AccountParam = &param
	}
	return out
}

func toIDs(values []ids.UUID) *[]ledgerrest.Id {
	out := make([]ledgerrest.Id, 0, len(values))
	for _, value := range values {
		out = append(out, contractkit.ToID(value))
	}
	return &out
}
