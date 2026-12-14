package query

import (
	"context"

	"github.com/kumi-labs/kumi-core/go/page"

	"github.com/kumi-labs/core-kura/internal/catalog/domain"
)

type ListAssets struct {
	assets domain.AssetRepository
}

func NewListAssets(assets domain.AssetRepository) *ListAssets {
	return &ListAssets{assets: assets}
}

func (uc *ListAssets) Execute(ctx context.Context, req page.Request) (result page.Page[domain.Asset], err error) {
	ctx, span := startCatalogSpan(ctx, "list_assets")
	defer func() { endCatalogSpan(span, err) }()

	items, err := uc.assets.ListAssets(ctx, req)
	if err != nil {
		return page.Page[domain.Asset]{}, err
	}
	return page.Build(items, req, cursorOfAsset), nil
}

func cursorOfAsset(item domain.Asset) page.Cursor {
	return page.Cursor{ID: item.ID}
}
