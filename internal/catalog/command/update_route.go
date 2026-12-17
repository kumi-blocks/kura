package command

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/catalog/domain"
)

type UpdateRouteInput struct {
	LedgerID ids.UUID
	Code     string
	Draft    domain.RouteDraft
}

type UpdateRoute struct {
	uow    domain.CatalogUnitOfWork
	routes domain.RouteRepository
	events domain.CatalogEventRecorder
	ids    *ids.Generator
}

func NewUpdateRoute(uow domain.CatalogUnitOfWork, routes domain.RouteRepository, events domain.CatalogEventRecorder, generator *ids.Generator) *UpdateRoute {
	return &UpdateRoute{uow: uow, routes: routes, events: events, ids: generator}
}

func (uc *UpdateRoute) Execute(ctx context.Context, in UpdateRouteInput) (route domain.Route, err error) {
	ctx, span := startCatalogSpan(ctx, "update_route")
	defer func() { endCatalogSpan(span, err) }()

	id, err := uc.ids.NewV7()
	if err != nil {
		return domain.Route{}, err
	}
	if validateErr := domain.NewRoute(id, in.LedgerID, in.Code, in.Draft).Validate(); validateErr != nil {
		return domain.Route{}, validateErr
	}
	err = uc.uow.RunInTx(ctx, func(ctx context.Context) error {
		current, lockErr := uc.routes.LockLatestRoute(ctx, in.LedgerID, in.Code)
		if lockErr != nil {
			return lockErr
		}
		updated, saveErr := saveRouteVersion(ctx, uc.routes, current.PublishVersion(id, in.Draft))
		if saveErr != nil {
			return saveErr
		}
		route = updated
		return recordRouteEvent(ctx, uc.events, route, "updated")
	})
	return route, err
}
