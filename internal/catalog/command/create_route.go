package command

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/catalog/domain"
)

type CreateRouteInput struct {
	LedgerID ids.UUID
	Code     string
	Draft    domain.RouteDraft
}

type CreateRoute struct {
	uow    domain.CatalogUnitOfWork
	routes domain.RouteRepository
	events domain.CatalogEventRecorder
	ids    *ids.Generator
}

func NewCreateRoute(uow domain.CatalogUnitOfWork, routes domain.RouteRepository, events domain.CatalogEventRecorder, generator *ids.Generator) *CreateRoute {
	return &CreateRoute{uow: uow, routes: routes, events: events, ids: generator}
}

func (uc *CreateRoute) Execute(ctx context.Context, in CreateRouteInput) (route domain.Route, err error) {
	ctx, span := startCatalogSpan(ctx, "create_route")
	defer func() { endCatalogSpan(span, err) }()

	id, err := uc.ids.NewV7()
	if err != nil {
		return domain.Route{}, err
	}
	draft := domain.NewRoute(id, in.LedgerID, in.Code, in.Draft)
	if validateErr := draft.Validate(); validateErr != nil {
		return domain.Route{}, validateErr
	}
	err = uc.uow.RunInTx(ctx, func(ctx context.Context) error {
		created, saveErr := saveRouteVersion(ctx, uc.routes, draft)
		if saveErr != nil {
			return saveErr
		}
		route = created
		return recordRouteEvent(ctx, uc.events, route, "created")
	})
	return route, err
}

func saveRouteVersion(ctx context.Context, routes domain.RouteRepository, route domain.Route) (domain.Route, error) {
	if err := routes.CheckRouteReferences(ctx, route.LedgerID, route.ListFixedAccountIDs(), route.ListAssets()); err != nil {
		return domain.Route{}, err
	}
	return routes.InsertRoute(ctx, route)
}

func recordRouteEvent(ctx context.Context, events domain.CatalogEventRecorder, route domain.Route, verb string) error {
	return events.RecordEvent(ctx, domain.CatalogEvent{
		AggregateType: domain.AggregateRoute, AggregateID: route.LedgerID.String() + "/" + route.Code, Version: route.Version,
		Verb: verb, Subject: route,
	})
}
