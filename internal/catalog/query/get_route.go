package query

import (
	"context"

	"github.com/kumi-labs/kumi-core/go/ids"

	"github.com/kumi-labs/core-kura/internal/catalog/domain"
)

type GetRouteInput struct {
	LedgerID   ids.UUID
	Code       string
	Version    int64
	MinVersion *int64
}

type GetRoute struct {
	routes domain.RouteRepository
}

func NewGetRoute(routes domain.RouteRepository) *GetRoute {
	return &GetRoute{routes: routes}
}

func (uc *GetRoute) Execute(ctx context.Context, in GetRouteInput) (result domain.Route, err error) {
	ctx, span := startCatalogSpan(ctx, "get_route")
	defer func() { endCatalogSpan(span, err) }()

	if in.Version > 0 {
		return uc.routes.GetRouteVersion(ctx, in.LedgerID, in.Code, in.Version)
	}
	if result, err = uc.routes.GetRoute(ctx, in.LedgerID, in.Code); err != nil {
		return domain.Route{}, err
	}
	return result, checkMinVersion(result.Version, in.MinVersion)
}
