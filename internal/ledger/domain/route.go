package domain

import (
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/money"

	"github.com/kumi-blocks/kura/internal/catalog/catalogapi"
)

var (
	ErrUnknownRoute  = catalogapi.ErrUnknownRoute
	ErrRouteMismatch = catalogapi.ErrRouteMismatch
)

type RouteCall struct {
	Code     string
	Version  int64
	Amount   int64
	Accounts map[string]ids.UUID
}

type routeSide struct {
	asset     string
	direction catalogapi.LegDirection
}

func (p Posting) ApplyRoute(route catalogapi.Route) (Posting, error) {
	call := p.Route
	if call == nil {
		return Posting{}, fmt.Errorf("posting has no route call")
	}
	if err := route.CheckActive(); err != nil {
		return Posting{}, err
	}
	if err := checkRouteAccounts(route, call.Accounts); err != nil {
		return Posting{}, err
	}
	amounts, err := computeRouteAmounts(route.Legs, call.Amount)
	if err != nil {
		return Posting{}, err
	}
	resolved := p
	resolved.RouteCode = route.Code
	resolved.RouteVersion = route.Version
	resolved.Legs = make([]Leg, 0, len(route.Legs))
	for i, leg := range route.Legs {
		if amounts[i] == 0 {
			continue
		}
		accountID := leg.AccountID
		if leg.AccountParam != "" {
			accountID = call.Accounts[leg.AccountParam]
		}
		resolved.Legs = append(resolved.Legs, Leg{
			AccountID:  accountID,
			Direction:  Direction(leg.Direction),
			Amount:     amounts[i],
			Asset:      money.Asset(leg.Asset),
			BalanceKey: leg.BalanceKey,
		})
	}
	return resolved, nil
}

func checkRouteAccounts(route catalogapi.Route, accounts map[string]ids.UUID) error {
	params := route.ListAccountParams()
	var missing, unknown []string
	for _, param := range params {
		if _, ok := accounts[param]; !ok {
			missing = append(missing, param)
		}
	}
	for param := range accounts {
		if !slices.Contains(params, param) {
			unknown = append(unknown, param)
		}
	}
	slices.Sort(unknown)
	switch {
	case len(missing) > 0:
		return errs.Newf(ErrRouteMismatch, "route %s needs the accounts %s.", route.Code, strings.Join(missing, ", "))
	case len(unknown) > 0:
		return errs.Newf(ErrRouteMismatch, "route %s has no account parameter %s.", route.Code, strings.Join(unknown, ", "))
	}
	return nil
}

func computeRouteAmounts(legs []catalogapi.RouteLeg, amount int64) ([]int64, error) {
	amounts := make([]int64, len(legs))
	shareBasisPoints := map[routeSide]int64{}
	lastShare := map[routeSide]int{}
	for i, leg := range legs {
		switch leg.Amount.Source {
		case catalogapi.RouteAmountFromCall:
			amounts[i] = amount
		case catalogapi.RouteAmountFixed:
			amounts[i] = leg.Amount.Value
		case catalogapi.RouteAmountShare:
			side := routeSide{asset: leg.Asset, direction: leg.Direction}
			amounts[i] = takeShare(big.NewInt(amount), leg.Amount.BasisPoints).Int64()
			shareBasisPoints[side] += leg.Amount.BasisPoints
			lastShare[side] = i
		default:
			return nil, fmt.Errorf("route leg %s has unknown amount source %q", leg.Name, leg.Amount.Source)
		}
	}
	for side, last := range lastShare {
		remainder := takeShare(big.NewInt(amount), shareBasisPoints[side])
		for i, leg := range legs {
			if i != last && leg.Amount.Source == catalogapi.RouteAmountShare && leg.Asset == side.asset && leg.Direction == side.direction {
				remainder.Sub(remainder, big.NewInt(amounts[i]))
			}
		}
		if !remainder.IsInt64() {
			return nil, errs.Newf(ErrAmountOverflow, "the %s %s shares overflow a 64-bit amount", side.asset, side.direction)
		}
		amounts[last] = remainder.Int64()
	}
	return amounts, nil
}

func takeShare(amount *big.Int, basisPoints int64) *big.Int {
	share := new(big.Int).Mul(amount, big.NewInt(basisPoints))
	return share.Quo(share, big.NewInt(catalogapi.FullShareBasisPoints))
}
