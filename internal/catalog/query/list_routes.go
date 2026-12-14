package query

import (
	"context"

	"github.com/kumi-labs/kumi-core/go/ids"
	"github.com/kumi-labs/kumi-core/go/page"

	"github.com/kumi-labs/core-kura/internal/catalog/domain"
)

type ListRoutesInput struct {
	LedgerID ids.UUID
	Request  page.Request
}

type ListRoutes struct {
	routes domain.RouteRepository
}

func NewListRoutes(routes domain.RouteRepository) *ListRoutes {
	return &ListRoutes{routes: routes}
}

func (uc *ListRoutes) Execute(ctx context.Context, in ListRoutesInput) (result page.Page[domain.Route], err error) {
	ctx, span := startCatalogSpan(ctx, "list_routes")
	defer func() { endCatalogSpan(span, err) }()

	items, err := uc.routes.ListRoutes(ctx, in.LedgerID, in.Request)
	if err != nil {
		return page.Page[domain.Route]{}, err
	}
	return page.Build(items, in.Request, cursorOfRoute), nil
}

func cursorOfRoute(item domain.Route) page.Cursor {
	return page.Cursor{Key: item.Code, ID: item.ID}
}
