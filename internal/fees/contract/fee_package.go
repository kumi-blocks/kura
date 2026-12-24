package contract

import (
	"strconv"

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/fees/domain"
	"github.com/kumi-blocks/kura/internal/platform/contractkit"
)

func ToFeePackage(p domain.FeePackage) apitypes.FeePackage {
	out := apitypes.FeePackage{
		ID:        contractkit.ToID(p.ID),
		LedgerID:  contractkit.ToID(p.LedgerID),
		RouteCode: p.RouteCode,
		Version:   p.Version,
		Status:    apitypes.FeePackageStatus(p.Status),
		Fees:      make([]apitypes.Fee, 0, len(p.Fees)),
		Exemptions: apitypes.FeeExemptions{
			AccountIDs:   toIDs(p.Exemptions.AccountIDs),
			HolderIDs:    toIDs(p.Exemptions.HolderIDs),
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

func toFee(f domain.Fee) apitypes.Fee {
	out := apitypes.Fee{
		Name:   f.Name,
		Asset:  f.Asset,
		Debit:  toFeeAccount(f.Debit),
		Credit: toFeeAccount(f.Credit),
		Tiers:  make([]apitypes.FeeTier, 0, len(f.Tiers)),
	}
	for _, tier := range f.Tiers {
		fixed := strconv.FormatInt(tier.Fixed, 10)
		basisPoints := int32(tier.BasisPoints) //nolint:gosec // the domain limits it to 10000
		out.Tiers = append(out.Tiers, apitypes.FeeTier{FromAmount: strconv.FormatInt(tier.FromAmount, 10), Fixed: &fixed, BasisPoints: &basisPoints})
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

func toFeeAccount(a domain.FeeAccount) apitypes.FeeAccount {
	balanceKey := a.BalanceKey
	out := apitypes.FeeAccount{BalanceKey: &balanceKey}
	if !a.AccountID.IsNil() {
		accountID := contractkit.ToID(a.AccountID)
		out.AccountID = &accountID
	}
	if a.AccountParam != "" {
		param := a.AccountParam
		out.AccountParam = &param
	}
	return out
}

func toIDs(values []ids.UUID) *[]apitypes.ID {
	out := make([]apitypes.ID, 0, len(values))
	for _, value := range values {
		out = append(out, contractkit.ToID(value))
	}
	return &out
}
