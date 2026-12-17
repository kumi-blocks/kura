package domain

import (
	"math"
	"math/rand/v2"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/catalog/catalogapi"
)

func buildParamLeg(name string, direction catalogapi.LegDirection, amount catalogapi.RouteAmount) catalogapi.RouteLeg {
	return catalogapi.RouteLeg{Name: name, AccountParam: name, Direction: direction, Asset: "BRL", BalanceKey: DefaultBalanceKey, Amount: amount}
}

func buildActiveRoute(legs ...catalogapi.RouteLeg) catalogapi.Route {
	return catalogapi.Route{Code: "cashback.credit", Version: 3, Status: "active", Legs: legs}
}

func share(basisPoints int64) catalogapi.RouteAmount {
	return catalogapi.RouteAmount{Source: catalogapi.RouteAmountShare, BasisPoints: basisPoints}
}

var fromCall = catalogapi.RouteAmount{Source: catalogapi.RouteAmountFromCall}

func TestApplyRouteBuildsTheLegs(t *testing.T) {
	funding := ids.NewV7()
	customer, partner := ids.NewV7(), ids.NewV7()
	route := buildActiveRoute(
		catalogapi.RouteLeg{Name: "funding", AccountID: funding, Direction: "debit", Asset: "BRL", BalanceKey: "cashback", Amount: fromCall},
		buildParamLeg("customer", "credit", share(3333)),
		buildParamLeg("partner", "credit", share(6667)),
	)
	posting := Posting{Route: &RouteCall{Code: "cashback.credit", Amount: 100, Accounts: map[string]ids.UUID{"customer": customer, "partner": partner}}}
	resolved, err := posting.ApplyRoute(route)
	if err != nil {
		t.Fatal(err)
	}
	want := []Leg{
		{AccountID: funding, Direction: DirectionDebit, Amount: 100, Asset: "BRL", BalanceKey: "cashback"},
		{AccountID: customer, Direction: DirectionCredit, Amount: 33, Asset: "BRL", BalanceKey: DefaultBalanceKey},
		{AccountID: partner, Direction: DirectionCredit, Amount: 67, Asset: "BRL", BalanceKey: DefaultBalanceKey},
	}
	if len(resolved.Legs) != len(want) {
		t.Fatalf("legs = %+v", resolved.Legs)
	}
	for i := range want {
		if resolved.Legs[i] != want[i] {
			t.Errorf("leg %d = %+v, want %+v", i, resolved.Legs[i], want[i])
		}
	}
	if resolved.RouteCode != "cashback.credit" || resolved.RouteVersion != 3 {
		t.Fatalf("route = %s v%d", resolved.RouteCode, resolved.RouteVersion)
	}
	if err := resolved.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestApplyRouteLeavesOutZeroLegs(t *testing.T) {
	route := buildActiveRoute(
		buildParamLeg("payer", "debit", fromCall),
		buildParamLeg("merchant", "credit", share(9990)),
		buildParamLeg("fee", "credit", share(5)),
		buildParamLeg("tax", "credit", share(5)),
	)
	accounts := map[string]ids.UUID{"payer": ids.NewV7(), "merchant": ids.NewV7(), "fee": ids.NewV7(), "tax": ids.NewV7()}
	resolved, err := Posting{Route: &RouteCall{Amount: 100, Accounts: accounts}}.ApplyRoute(route)
	if err != nil {
		t.Fatal(err)
	}
	if len(resolved.Legs) != 3 || resolved.Legs[1].Amount != 99 || resolved.Legs[2].Amount != 1 {
		t.Fatalf("legs = %+v", resolved.Legs)
	}
	if err := resolved.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestApplyRouteRefusals(t *testing.T) {
	route := buildActiveRoute(buildParamLeg("payer", "debit", fromCall), buildParamLeg("payee", "credit", fromCall))
	inactive := route
	inactive.Status = "inactive"
	both := map[string]ids.UUID{"payer": ids.NewV7(), "payee": ids.NewV7()}
	cases := []struct {
		name     string
		route    catalogapi.Route
		accounts map[string]ids.UUID
		want     errs.Definition
	}{
		{"missing account", route, map[string]ids.UUID{"payer": ids.NewV7()}, ErrRouteMismatch},
		{"unknown account parameter", route, map[string]ids.UUID{"payer": ids.NewV7(), "payee": ids.NewV7(), "extra": ids.NewV7()}, ErrRouteMismatch},
		{"inactive", inactive, both, catalogapi.ErrRouteInactive},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Posting{Route: &RouteCall{Amount: 10, Accounts: tc.accounts}}.ApplyRoute(tc.route)
			assertCode(t, err, tc.want)
		})
	}
}

func TestRouteSidesThatOverflowAreRefused(t *testing.T) {
	route := buildActiveRoute(
		buildParamLeg("a", "debit", fromCall), buildParamLeg("b", "debit", fromCall),
		buildParamLeg("c", "credit", share(10000)), buildParamLeg("d", "credit", share(10000)),
	)
	accounts := map[string]ids.UUID{"a": ids.NewV7(), "b": ids.NewV7(), "c": ids.NewV7(), "d": ids.NewV7()}
	resolved, err := Posting{Route: &RouteCall{Amount: math.MaxInt64, Accounts: accounts}}.ApplyRoute(route)
	if err != nil {
		t.Fatal(err)
	}
	assertCode(t, resolved.Validate(), ErrAmountOverflow)
}

func TestApplyRouteAlwaysBalances(t *testing.T) {
	rng := rand.New(rand.NewPCG(42, 7))
	for round := range 2000 {
		route, accounts := buildRandomBalancedRoute(rng)
		amount := 1 + rng.Int64N(1_000_000_000)
		resolved, err := Posting{Route: &RouteCall{Amount: amount, Accounts: accounts}}.ApplyRoute(route)
		if err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		if err := resolved.Validate(); err != nil {
			t.Fatalf("round %d: route %+v amount %d: %v", round, route.Legs, amount, err)
		}
	}
}

func buildRandomBalancedRoute(rng *rand.Rand) (catalogapi.Route, map[string]ids.UUID) {
	accounts := map[string]ids.UUID{}
	var legs []catalogapi.RouteLeg
	addLeg := func(direction catalogapi.LegDirection, amount catalogapi.RouteAmount) {
		name := string(rune('a'+len(legs)%26)) + string(rune('a'+len(legs)/26))
		accounts[name] = ids.NewV7()
		legs = append(legs, buildParamLeg(name, direction, amount))
	}
	for _, direction := range []catalogapi.LegDirection{"debit", "credit"} {
		remaining := int64(catalogapi.FullShareBasisPoints)
		for remaining > 0 {
			bp := 1 + rng.Int64N(remaining)
			if rng.IntN(3) == 0 {
				bp = remaining
			}
			addLeg(direction, share(bp))
			remaining -= bp
		}
	}
	if rng.IntN(2) == 0 {
		addLeg("debit", fromCall)
		addLeg("credit", fromCall)
	}
	return catalogapi.Route{Code: "random", Version: 1, Status: "active", Legs: legs}, accounts
}
