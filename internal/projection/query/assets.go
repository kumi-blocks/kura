package query

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/page"

	"github.com/kumi-blocks/kura/internal/projection/domain"
)

type GetAssetInput struct {
	Code       string
	MinVersion *int64
}

type GetAsset struct {
	readModel domain.CatalogReadModel
}

func NewGetAsset(readModel domain.CatalogReadModel) *GetAsset {
	return &GetAsset{readModel: readModel}
}

func (uc *GetAsset) Execute(ctx context.Context, in GetAssetInput) (domain.Snapshot, error) {
	return readSnapshot(ctx, "get_asset", in.MinVersion, func(ctx context.Context) (domain.Snapshot, error) {
		return uc.readModel.GetAsset(ctx, in.Code)
	})
}

type ListAssets struct {
	readModel domain.CatalogReadModel
}

func NewListAssets(readModel domain.CatalogReadModel) *ListAssets {
	return &ListAssets{readModel: readModel}
}

func (uc *ListAssets) Execute(ctx context.Context, req page.Request) (page.Page[domain.Snapshot], error) {
	return listSnapshots(ctx, "list_assets", req, cursorOfID, func(ctx context.Context) ([]domain.Snapshot, error) {
		return uc.readModel.ListAssets(ctx, req)
	})
}
