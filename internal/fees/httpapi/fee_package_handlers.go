package httpapi

import (
	"fmt"
	"net/http"
	"regexp"
	"strconv"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-labs/kumi-core/go/ids"

	"github.com/kumi-labs/core-kura/internal/fees/command"
	"github.com/kumi-labs/core-kura/internal/fees/contract"
	"github.com/kumi-labs/core-kura/internal/fees/domain"
	"github.com/kumi-labs/core-kura/internal/fees/query"
	"github.com/kumi-labs/core-kura/internal/platform/contractkit"
	"github.com/kumi-labs/core-kura/internal/platform/httpkit"
)

const maxDescriptionLength = 500

var (
	routeCodePattern      = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)
	feeNamePattern        = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	positiveAmountPattern = regexp.MustCompile(`^[1-9][0-9]*$`)
	amountPattern         = regexp.MustCompile(`^(0|[1-9][0-9]*)$`)
)

func (f *FeeRoutes) putFeePackage(w http.ResponseWriter, r *http.Request) error {
	if err := httpkit.CheckIdempotencyKey(r); err != nil {
		return err
	}
	ledgerID, routeCode, err := readFeePath(r)
	if err != nil {
		return err
	}
	var body ledgerrest.PutFeePackageRequest
	if decodeErr := httpkit.DecodeBody(w, r, &body, "fees"); decodeErr != nil {
		return decodeErr
	}
	var problems httpkit.FieldErrors
	draft := readFeePackageDraft(&problems, body)
	if problemsErr := problems.ToError(); problemsErr != nil {
		return problemsErr
	}
	out, err := f.useCases.PutFeePackage.Execute(r.Context(), command.PutFeePackageInput{LedgerID: ledgerID, RouteCode: routeCode, Draft: draft})
	if err != nil {
		return err
	}
	status := http.StatusOK
	if out.Created {
		status = http.StatusCreated
	}
	return f.respond(r.Context(), w, status, contract.ToFeePackage(out.Package))
}

func (f *FeeRoutes) deactivateFeePackage(w http.ResponseWriter, r *http.Request) error {
	if err := httpkit.CheckIdempotencyKey(r); err != nil {
		return err
	}
	ledgerID, routeCode, err := readFeePath(r)
	if err != nil {
		return err
	}
	pkg, err := f.useCases.DeactivateFeePackage.Execute(r.Context(), command.DeactivateFeePackageInput{LedgerID: ledgerID, RouteCode: routeCode})
	if err != nil {
		return err
	}
	return f.respond(r.Context(), w, http.StatusOK, contract.ToFeePackage(pkg))
}

func (f *FeeRoutes) getFeePackage(w http.ResponseWriter, r *http.Request) error {
	ledgerID, routeCode, err := readFeePath(r)
	if err != nil {
		return err
	}
	minVersion, err := httpkit.ReadMinVersion(r)
	if err != nil {
		return err
	}
	pkg, err := f.useCases.GetFeePackage.Execute(r.Context(), query.GetFeePackageInput{LedgerID: ledgerID, RouteCode: routeCode, MinVersion: minVersion})
	if err != nil {
		return err
	}
	return f.respond(r.Context(), w, http.StatusOK, contract.ToFeePackage(pkg))
}

func (f *FeeRoutes) getFeePackageVersion(w http.ResponseWriter, r *http.Request) error {
	ledgerID, routeCode, err := readFeePath(r)
	if err != nil {
		return err
	}
	version, err := strconv.ParseInt(r.PathValue("fee_version"), 10, 64)
	if err != nil || version < 1 {
		var problems httpkit.FieldErrors
		problems.Add("fee_version", "must be a positive integer")
		return problems.ToError()
	}
	pkg, err := f.useCases.GetFeePackage.Execute(r.Context(), query.GetFeePackageInput{LedgerID: ledgerID, RouteCode: routeCode, Version: version})
	if err != nil {
		return err
	}
	return f.respond(r.Context(), w, http.StatusOK, contract.ToFeePackage(pkg))
}

func readFeePath(r *http.Request) (ids.UUID, string, error) {
	ledgerID, err := httpkit.ReadPathID(r, "ledger_id")
	if err != nil {
		return ids.Nil, "", err
	}
	var problems httpkit.FieldErrors
	routeCode := r.PathValue("route_code")
	problems.CheckPattern("route_code", routeCode, routeCodePattern)
	return ledgerID, routeCode, problems.ToError()
}

func readFeePackageDraft(problems *httpkit.FieldErrors, body ledgerrest.PutFeePackageRequest) domain.FeePackageDraft {
	problems.CheckOptionalLength("description", body.Description, 0, maxDescriptionLength)
	problems.CheckMetadata(body.Metadata)
	draft := domain.FeePackageDraft{Metadata: httpkit.ReadMetadata(body.Metadata), Fees: make([]domain.Fee, 0, len(body.Fees))}
	if body.Description != nil {
		draft.Description = *body.Description
	}
	for i, fee := range body.Fees {
		draft.Fees = append(draft.Fees, readFee(problems, fmt.Sprintf("fees[%d]", i), fee))
	}
	if body.Exemptions != nil {
		draft.Exemptions = readExemptions(*body.Exemptions)
	}
	return draft
}

func readFee(problems *httpkit.FieldErrors, field string, fee ledgerrest.Fee) domain.Fee {
	problems.CheckPattern(field+".name", fee.Name, feeNamePattern)
	problems.CheckPattern(field+".asset", fee.Asset, httpkit.AssetCodePattern)
	out := domain.Fee{
		Name:   fee.Name,
		Asset:  fee.Asset,
		Debit:  readFeeAccount(problems, field+".debit", fee.Debit),
		Credit: readFeeAccount(problems, field+".credit", fee.Credit),
		Tiers:  make([]domain.FeeTier, 0, len(fee.Tiers)),
	}
	for i, tier := range fee.Tiers {
		tierField := fmt.Sprintf("%s.tiers[%d]", field, i)
		parsed := domain.FeeTier{FromAmount: readAmount(problems, tierField+".from_amount", tier.FromAmount, amountPattern)}
		if tier.Fixed != nil {
			parsed.Fixed = readAmount(problems, tierField+".fixed", *tier.Fixed, amountPattern)
		}
		if tier.BasisPoints != nil {
			parsed.BasisPoints = int64(*tier.BasisPoints)
		}
		out.Tiers = append(out.Tiers, parsed)
	}
	if fee.Minimum != nil {
		out.Minimum = readAmount(problems, field+".minimum", *fee.Minimum, positiveAmountPattern)
	}
	if fee.Maximum != nil {
		out.Maximum = readAmount(problems, field+".maximum", *fee.Maximum, positiveAmountPattern)
	}
	return out
}

func readFeeAccount(problems *httpkit.FieldErrors, field string, account ledgerrest.FeeAccount) domain.FeeAccount {
	out := domain.FeeAccount{BalanceKey: domain.DefaultBalanceKey}
	if account.AccountId != nil {
		out.AccountID = contractkit.FromID(*account.AccountId)
	}
	if account.AccountParam != nil {
		problems.CheckPattern(field+".account_param", *account.AccountParam, feeNamePattern)
		out.AccountParam = *account.AccountParam
	}
	if account.BalanceKey != nil {
		problems.CheckPattern(field+".balance_key", *account.BalanceKey, httpkit.BalanceKeyPattern)
		out.BalanceKey = *account.BalanceKey
	}
	return out
}

func readExemptions(body ledgerrest.FeeExemptions) domain.Exemptions {
	var out domain.Exemptions
	if body.AccountIds != nil {
		for _, id := range *body.AccountIds {
			out.AccountIDs = append(out.AccountIDs, contractkit.FromID(id))
		}
	}
	if body.HolderIds != nil {
		for _, id := range *body.HolderIds {
			out.HolderIDs = append(out.HolderIDs, contractkit.FromID(id))
		}
	}
	if body.FreePerMonth != nil {
		out.FreePerMonth = *body.FreePerMonth
	}
	return out
}

func readAmount(problems *httpkit.FieldErrors, field, raw string, pattern *regexp.Regexp) int64 {
	value, err := strconv.ParseInt(raw, 10, 64)
	if !pattern.MatchString(raw) || err != nil {
		problems.Add(field, "must be an integer string in minor units that fits a signed 64-bit integer")
		return 0
	}
	return value
}
