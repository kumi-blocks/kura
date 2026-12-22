package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"strconv"

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/kura/internal/fees/command"
	"github.com/kumi-blocks/kura/internal/fees/contract"
	"github.com/kumi-blocks/kura/internal/fees/domain"
	"github.com/kumi-blocks/kura/internal/platform/contractkit"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

func (f *FeeRoutes) putFeePackage(ctx context.Context, in *putFeePackageInput) (*feePackageOutput, error) {
	var problems httpkit.FieldErrors
	draft := readFeePackageDraft(&problems, in.Body)
	if err := problems.ToError(); err != nil {
		return nil, err
	}
	out, replayed, err := f.useCases.PutFeePackage.Execute(ctx, in.IdempotencyKey, command.PutFeePackageInput{LedgerID: in.LedgerID, RouteCode: in.RouteCode, Draft: draft})
	if err != nil {
		return nil, httpkit.MarkReplayedError(err, replayed)
	}
	status := http.StatusOK
	if out.Created {
		status = http.StatusCreated
	}
	return &feePackageOutput{Status: status, IdempotentReplayed: httpkit.MarkReplayed(replayed), Body: contract.ToFeePackage(out.Package)}, nil
}

func (f *FeeRoutes) deactivateFeePackage(ctx context.Context, in *deactivateFeePackageInput) (*feePackageOutput, error) {
	pkg, replayed, err := f.useCases.DeactivateFeePackage.Execute(ctx, in.IdempotencyKey, command.DeactivateFeePackageInput{LedgerID: in.LedgerID, RouteCode: in.RouteCode})
	if err != nil {
		return nil, httpkit.MarkReplayedError(err, replayed)
	}
	return &feePackageOutput{Status: http.StatusOK, IdempotentReplayed: httpkit.MarkReplayed(replayed), Body: contract.ToFeePackage(pkg)}, nil
}

func readFeePackageDraft(problems *httpkit.FieldErrors, body apitypes.PutFeePackageRequest) domain.FeePackageDraft {
	draft := domain.FeePackageDraft{Fees: make([]domain.Fee, 0, len(body.Fees))}
	if body.Metadata != nil {
		draft.Metadata = *body.Metadata
	}
	if body.Description != nil {
		draft.Description = *body.Description
	}
	for i, fee := range body.Fees {
		draft.Fees = append(draft.Fees, readFee(problems, fmt.Sprintf("body.fees[%d]", i), fee))
	}
	if body.Exemptions != nil {
		draft.Exemptions = readExemptions(*body.Exemptions)
	}
	return draft
}

func readFee(problems *httpkit.FieldErrors, field string, fee apitypes.Fee) domain.Fee {
	out := domain.Fee{
		Name:   fee.Name,
		Asset:  fee.Asset,
		Debit:  readFeeAccount(fee.Debit),
		Credit: readFeeAccount(fee.Credit),
		Tiers:  make([]domain.FeeTier, 0, len(fee.Tiers)),
	}
	for i, tier := range fee.Tiers {
		tierField := fmt.Sprintf("%s.tiers[%d]", field, i)
		parsed := domain.FeeTier{FromAmount: readAmount(problems, tierField+".from_amount", tier.FromAmount)}
		if tier.Fixed != nil {
			parsed.Fixed = readAmount(problems, tierField+".fixed", *tier.Fixed)
		}
		if tier.BasisPoints != nil {
			parsed.BasisPoints = int64(*tier.BasisPoints)
		}
		out.Tiers = append(out.Tiers, parsed)
	}
	if fee.Minimum != nil {
		out.Minimum = readAmount(problems, field+".minimum", *fee.Minimum)
	}
	if fee.Maximum != nil {
		out.Maximum = readAmount(problems, field+".maximum", *fee.Maximum)
	}
	return out
}

func readFeeAccount(account apitypes.FeeAccount) domain.FeeAccount {
	out := domain.FeeAccount{BalanceKey: domain.DefaultBalanceKey}
	if account.AccountID != nil {
		out.AccountID = contractkit.FromID(*account.AccountID)
	}
	if account.AccountParam != nil {
		out.AccountParam = *account.AccountParam
	}
	if account.BalanceKey != nil {
		out.BalanceKey = *account.BalanceKey
	}
	return out
}

func readExemptions(body apitypes.FeeExemptions) domain.Exemptions {
	var out domain.Exemptions
	if body.AccountIDs != nil {
		for _, id := range *body.AccountIDs {
			out.AccountIDs = append(out.AccountIDs, contractkit.FromID(id))
		}
	}
	if body.HolderIDs != nil {
		for _, id := range *body.HolderIDs {
			out.HolderIDs = append(out.HolderIDs, contractkit.FromID(id))
		}
	}
	if body.FreePerMonth != nil {
		out.FreePerMonth = *body.FreePerMonth
	}
	return out
}

func readAmount(problems *httpkit.FieldErrors, field, raw string) int64 {
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		problems.Add(field, "must be an integer string in minor units that fits a signed 64-bit integer")
		return 0
	}
	return value
}
