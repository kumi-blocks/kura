package query

import (
	"context"

	"github.com/kumi-labs/core-kura/internal/catalog/domain"
)

type GetAssetInput struct {
	Code       string
	MinVersion *int64
}

type GetAsset struct {
	assets domain.AssetRepository
}

func NewGetAsset(assets domain.AssetRepository) *GetAsset {
	return &GetAsset{assets: assets}
}

func (uc *GetAsset) Execute(ctx context.Context, in GetAssetInput) (result domain.Asset, err error) {
	ctx, span := startCatalogSpan(ctx, "get_asset")
	defer func() { endCatalogSpan(span, err) }()

	if result, err = uc.assets.GetAsset(ctx, in.Code); err != nil {
		return domain.Asset{}, err
	}
	return result, checkMinVersion(result.Version, in.MinVersion)
}
