package contract

import (
	"strconv"

	"github.com/kumi-blocks/kura/internal/apitypes"

	"github.com/kumi-blocks/kura/internal/catalog/domain"
	"github.com/kumi-blocks/kura/internal/platform/contractkit"
)

func ToRoute(r domain.Route) apitypes.Route {
	route := apitypes.Route{
		ID:        contractkit.ToID(r.ID),
		LedgerID:  contractkit.ToID(r.LedgerID),
		Code:      r.Code,
		Version:   r.Version,
		Status:    apitypes.RouteStatus(r.Status),
		Legs:      make([]apitypes.RouteLeg, 0, len(r.Legs)),
		Metadata:  contractkit.ToMetadata(r.Metadata),
		CreatedAt: contractkit.ToTimestamp(r.CreatedAt),
	}
	if r.Description != "" {
		route.Description = &r.Description
	}
	for _, leg := range r.Legs {
		route.Legs = append(route.Legs, toRouteLeg(leg))
	}
	return route
}

func toRouteLeg(leg domain.RouteLeg) apitypes.RouteLeg {
	balanceKey := leg.BalanceKey
	out := apitypes.RouteLeg{
		Name:       leg.Name,
		Direction:  apitypes.Direction(leg.Direction),
		Asset:      leg.Asset,
		BalanceKey: &balanceKey,
		Amount:     apitypes.RouteAmount{Source: apitypes.RouteAmountSource(leg.Amount.Source)},
	}
	if !leg.AccountID.IsNil() {
		accountID := contractkit.ToID(leg.AccountID)
		out.AccountID = &accountID
	}
	if leg.AccountParam != "" {
		param := leg.AccountParam
		out.AccountParam = &param
	}
	switch leg.Amount.Source {
	case domain.RouteAmountFixed:
		value := strconv.FormatInt(leg.Amount.Value, 10)
		out.Amount.Value = &value
	case domain.RouteAmountShare:
		basisPoints := int32(leg.Amount.BasisPoints) //nolint:gosec // the domain limits it to 10000
		out.Amount.BasisPoints = &basisPoints
	}
	return out
}
