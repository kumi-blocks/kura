package contract

import (
	"strconv"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"

	"github.com/kumi-labs/core-kura/internal/catalog/domain"
	"github.com/kumi-labs/core-kura/internal/platform/contractkit"
)

func ToRoute(r domain.Route) ledgerrest.Route {
	route := ledgerrest.Route{
		Id:        contractkit.ToID(r.ID),
		LedgerId:  contractkit.ToID(r.LedgerID),
		Code:      r.Code,
		Version:   r.Version,
		Status:    ledgerrest.RouteStatus(r.Status),
		Legs:      make([]ledgerrest.RouteLeg, 0, len(r.Legs)),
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

func toRouteLeg(leg domain.RouteLeg) ledgerrest.RouteLeg {
	balanceKey := leg.BalanceKey
	out := ledgerrest.RouteLeg{
		Name:       leg.Name,
		Direction:  ledgerrest.Direction(leg.Direction),
		Asset:      leg.Asset,
		BalanceKey: &balanceKey,
		Amount:     ledgerrest.RouteAmount{Source: ledgerrest.RouteAmountSource(leg.Amount.Source)},
	}
	if !leg.AccountID.IsNil() {
		accountID := contractkit.ToID(leg.AccountID)
		out.AccountId = &accountID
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
		basisPoints := int32(leg.Amount.BasisPoints)
		out.Amount.BasisPoints = &basisPoints
	}
	return out
}
