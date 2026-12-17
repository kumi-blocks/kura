package command

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/catalog/domain"
)

type DeactivateRouteInput struct {
	LedgerID ids.UUID
	Code     string
}

type DeactivateRoute struct {
	uow    domain.CatalogUnitOfWork
	routes domain.RouteRepository
	events domain.CatalogEventRecorder
	ids    *ids.Generator
}

func NewDeactivateRoute(uow domain.CatalogUnitOfWork, routes domain.RouteRepository, events domain.CatalogEventRecorder, generator *ids.Generator) *DeactivateRoute {
	return &DeactivateRoute{uow: uow, routes: routes, events: events, ids: generator}
}

func (uc *DeactivateRoute) Execute(ctx context.Context, in DeactivateRouteInput) (route domain.Route, err error) {
	ctx, span := startCatalogSpan(ctx, "deactivate_route")
	defer func() { endCatalogSpan(span, err) }()

	id, err := uc.ids.NewV7()
	if err != nil {
		return domain.Route{}, err
	}
	err = uc.uow.RunInTx(ctx, func(ctx context.Context) error {
		current, lockErr := uc.routes.LockLatestRoute(ctx, in.LedgerID, in.Code)
		if lockErr != nil {
			return lockErr
		}
		next, changed := current.Deactivate(id)
		if !changed {
			route = current
			return nil
		}
		deactivated, insertErr := uc.routes.InsertRoute(ctx, next)
		if insertErr != nil {
			return insertErr
		}
		route = deactivated
		return recordRouteEvent(ctx, uc.events, route, "deactivated")
	})
	return route, err
}
