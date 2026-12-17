package query

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/page"

	"github.com/kumi-blocks/kura/internal/projection/domain"
)

type GetRouteInput struct {
	Ref        domain.RouteRef
	MinVersion *int64
}

type GetRoute struct {
	readModel domain.CatalogReadModel
}

func NewGetRoute(readModel domain.CatalogReadModel) *GetRoute {
	return &GetRoute{readModel: readModel}
}

func (uc *GetRoute) Execute(ctx context.Context, in GetRouteInput) (domain.Snapshot, error) {
	return readSnapshot(ctx, "get_route", in.MinVersion, func(ctx context.Context) (domain.Snapshot, error) {
		return uc.readModel.GetRoute(ctx, in.Ref)
	})
}

type ListRoutesInput struct {
	LedgerID ids.UUID
	Request  page.Request
}

type ListRoutes struct {
	readModel domain.CatalogReadModel
}

func NewListRoutes(readModel domain.CatalogReadModel) *ListRoutes {
	return &ListRoutes{readModel: readModel}
}

func (uc *ListRoutes) Execute(ctx context.Context, in ListRoutesInput) (page.Page[domain.Snapshot], error) {
	return listSnapshots(ctx, "list_routes", in.Request, cursorOfKey, func(ctx context.Context) ([]domain.Snapshot, error) {
		return uc.readModel.ListRoutes(ctx, in.LedgerID, in.Request)
	})
}

type GetFeePackageInput struct {
	Ref        domain.RouteRef
	MinVersion *int64
}

type GetFeePackage struct {
	readModel domain.CatalogReadModel
}

func NewGetFeePackage(readModel domain.CatalogReadModel) *GetFeePackage {
	return &GetFeePackage{readModel: readModel}
}

func (uc *GetFeePackage) Execute(ctx context.Context, in GetFeePackageInput) (domain.Snapshot, error) {
	return readSnapshot(ctx, "get_fee_package", in.MinVersion, func(ctx context.Context) (domain.Snapshot, error) {
		return uc.readModel.GetFeePackage(ctx, in.Ref)
	})
}
