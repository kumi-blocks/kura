package query

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/page"

	"github.com/kumi-blocks/kura/internal/projection/domain"
)

type GetHolderInput struct {
	ID         ids.UUID
	MinVersion *int64
}

type GetHolder struct {
	readModel domain.CatalogReadModel
}

func NewGetHolder(readModel domain.CatalogReadModel) *GetHolder {
	return &GetHolder{readModel: readModel}
}

func (uc *GetHolder) Execute(ctx context.Context, in GetHolderInput) (domain.Snapshot, error) {
	return readSnapshot(ctx, "get_holder", in.MinVersion, func(ctx context.Context) (domain.Snapshot, error) {
		return uc.readModel.GetHolder(ctx, in.ID)
	})
}

type ListHoldersInput struct {
	Filter  domain.HolderFilter
	Request page.Request
}

type ListHolders struct {
	readModel domain.CatalogReadModel
}

func NewListHolders(readModel domain.CatalogReadModel) *ListHolders {
	return &ListHolders{readModel: readModel}
}

func (uc *ListHolders) Execute(ctx context.Context, in ListHoldersInput) (page.Page[domain.Snapshot], error) {
	return listSnapshots(ctx, "list_holders", in.Request, cursorOfID, func(ctx context.Context) ([]domain.Snapshot, error) {
		return uc.readModel.ListHolders(ctx, in.Filter, in.Request)
	})
}
