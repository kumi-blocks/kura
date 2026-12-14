package query

import (
	"context"

	"github.com/kumi-labs/kumi-core/go/ids"

	"github.com/kumi-labs/core-kura/internal/fees/domain"
)

type GetFeePackageInput struct {
	LedgerID   ids.UUID
	RouteCode  string
	Version    int64
	MinVersion *int64
}

type GetFeePackage struct {
	packages domain.FeePackageRepository
}

func NewGetFeePackage(packages domain.FeePackageRepository) *GetFeePackage {
	return &GetFeePackage{packages: packages}
}

func (uc *GetFeePackage) Execute(ctx context.Context, in GetFeePackageInput) (result domain.FeePackage, err error) {
	ctx, span := startFeeSpan(ctx, "get_fee_package")
	defer func() { endFeeSpan(span, err) }()

	if in.Version > 0 {
		return uc.packages.GetFeePackageVersion(ctx, in.LedgerID, in.RouteCode, in.Version)
	}
	if result, err = uc.packages.GetFeePackage(ctx, in.LedgerID, in.RouteCode); err != nil {
		return domain.FeePackage{}, err
	}
	return result, checkMinVersion(result.Version, in.MinVersion)
}
