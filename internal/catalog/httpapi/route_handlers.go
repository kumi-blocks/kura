package httpapi

import (
	"context"
	"fmt"
	"strconv"

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/kura/internal/catalog/command"
	"github.com/kumi-blocks/kura/internal/catalog/contract"
	"github.com/kumi-blocks/kura/internal/catalog/domain"
	"github.com/kumi-blocks/kura/internal/platform/contractkit"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

func (c *CatalogRoutes) createRoute(ctx context.Context, in *createRouteInput) (*routeOutput, error) {
	var problems httpkit.FieldErrors
	draft := readRouteDraft(&problems, in.Body.Description, in.Body.Legs, in.Body.Metadata)
	if err := problems.ToError(); err != nil {
		return nil, err
	}
	route, replayed, err := c.useCases.CreateRoute.Execute(ctx, in.IdempotencyKey, command.CreateRouteInput{LedgerID: in.LedgerID, Code: in.Body.Code, Draft: draft})
	if err != nil {
		return nil, httpkit.MarkReplayedError(err, replayed)
	}
	return &routeOutput{IdempotentReplayed: httpkit.MarkReplayed(replayed), Body: contract.ToRoute(route)}, nil
}

func (c *CatalogRoutes) updateRoute(ctx context.Context, in *updateRouteInput) (*routeOutput, error) {
	var problems httpkit.FieldErrors
	draft := readRouteDraft(&problems, in.Body.Description, in.Body.Legs, in.Body.Metadata)
	if err := problems.ToError(); err != nil {
		return nil, err
	}
	route, replayed, err := c.useCases.UpdateRoute.Execute(ctx, in.IdempotencyKey, command.UpdateRouteInput{LedgerID: in.LedgerID, Code: in.RouteCode, Draft: draft})
	if err != nil {
		return nil, httpkit.MarkReplayedError(err, replayed)
	}
	return &routeOutput{IdempotentReplayed: httpkit.MarkReplayed(replayed), Body: contract.ToRoute(route)}, nil
}

func (c *CatalogRoutes) deactivateRoute(ctx context.Context, in *deactivateRouteInput) (*routeOutput, error) {
	route, replayed, err := c.useCases.DeactivateRoute.Execute(ctx, in.IdempotencyKey, command.DeactivateRouteInput{LedgerID: in.LedgerID, Code: in.RouteCode})
	if err != nil {
		return nil, httpkit.MarkReplayedError(err, replayed)
	}
	return &routeOutput{IdempotentReplayed: httpkit.MarkReplayed(replayed), Body: contract.ToRoute(route)}, nil
}

func readRouteDraft(problems *httpkit.FieldErrors, description *string, legs []apitypes.RouteLeg, metadata *apitypes.Metadata) domain.RouteDraft {
	draft := domain.RouteDraft{Metadata: readMetadata(metadata), Legs: make([]domain.RouteLeg, 0, len(legs))}
	if description != nil {
		draft.Description = *description
	}
	for i, leg := range legs {
		draft.Legs = append(draft.Legs, readRouteLeg(problems, fmt.Sprintf("body.legs[%d]", i), leg))
	}
	return draft
}

func readRouteLeg(problems *httpkit.FieldErrors, field string, leg apitypes.RouteLeg) domain.RouteLeg {
	out := domain.RouteLeg{
		Name:       leg.Name,
		Direction:  domain.LegDirection(leg.Direction),
		Asset:      leg.Asset,
		BalanceKey: domain.DefaultBalanceKey,
		Amount:     domain.RouteAmount{Source: domain.RouteAmountSource(leg.Amount.Source)},
	}
	if leg.BalanceKey != nil {
		out.BalanceKey = *leg.BalanceKey
	}
	if leg.AccountID != nil {
		out.AccountID = contractkit.FromID(*leg.AccountID)
	}
	if leg.AccountParam != nil {
		out.AccountParam = *leg.AccountParam
	}
	if leg.Amount.Value != nil {
		out.Amount.Value = readPositiveValue(problems, field+".amount.value", *leg.Amount.Value)
	}
	if leg.Amount.BasisPoints != nil {
		out.Amount.BasisPoints = int64(*leg.Amount.BasisPoints)
	}
	return out
}

// readPositiveValue takes a value the schema already checked as a positive integer string; it only has to fit a
// signed 64-bit integer.
func readPositiveValue(problems *httpkit.FieldErrors, field, raw string) int64 {
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		problems.Add(field, "must be a positive integer string that fits a signed 64-bit integer")
		return 0
	}
	return value
}
