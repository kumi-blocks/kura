package domain

import (
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

func buildRouteLeg(name string, direction LegDirection, asset string, amount RouteAmount) RouteLeg {
	return RouteLeg{Name: name, AccountParam: name, Direction: direction, Asset: asset, BalanceKey: DefaultBalanceKey, Amount: amount}
}

var (
	fromCall = RouteAmount{Source: RouteAmountFromCall}
	half     = RouteAmount{Source: RouteAmountShare, BasisPoints: 5000}
)

func TestRouteValidate(t *testing.T) {
	fixed := func(value int64) RouteAmount { return RouteAmount{Source: RouteAmountFixed, Value: value} }
	fixedAccount := buildRouteLeg("bank", LegCredit, "BRL", fromCall)
	fixedAccount.AccountParam, fixedAccount.AccountID = "", ids.NewV7()
	both := buildRouteLeg("both", LegCredit, "BRL", fromCall)
	both.AccountID = ids.NewV7()
	neither := buildRouteLeg("neither", LegCredit, "BRL", fromCall)
	neither.AccountParam = ""
	cases := []struct {
		name string
		legs []RouteLeg
		want errs.Definition
	}{
		{"amount against amount", []RouteLeg{buildRouteLeg("a", LegDebit, "BRL", fromCall), fixedAccount}, errs.Definition{}},
		{"amount against two halves", []RouteLeg{buildRouteLeg("a", LegDebit, "BRL", fromCall), buildRouteLeg("b", LegCredit, "BRL", half), buildRouteLeg("c", LegCredit, "BRL", half)}, errs.Definition{}},
		{"fixed fee on top", []RouteLeg{
			buildRouteLeg("a", LegDebit, "BRL", fromCall), buildRouteLeg("b", LegCredit, "BRL", fromCall),
			buildRouteLeg("c", LegDebit, "BRL", fixed(50)), buildRouteLeg("d", LegCredit, "BRL", fixed(50)),
		}, errs.Definition{}},
		{"shares do not cover the amount", []RouteLeg{buildRouteLeg("a", LegDebit, "BRL", fromCall), buildRouteLeg("b", LegCredit, "BRL", half)}, ErrUnbalancedRoute},
		{"fixed amounts differ", []RouteLeg{
			buildRouteLeg("a", LegDebit, "BRL", fixed(10)), buildRouteLeg("b", LegCredit, "BRL", fixed(9)),
		}, ErrUnbalancedRoute},
		{"balanced only across assets", []RouteLeg{buildRouteLeg("a", LegDebit, "BRL", fromCall), buildRouteLeg("b", LegCredit, "USD", fromCall)}, ErrUnbalancedRoute},
		{"duplicate names", []RouteLeg{buildRouteLeg("a", LegDebit, "BRL", fromCall), buildRouteLeg("a", LegCredit, "BRL", fromCall)}, errs.ValidationFailed},
		{"account id and param", []RouteLeg{buildRouteLeg("a", LegDebit, "BRL", fromCall), both}, errs.ValidationFailed},
		{"no account", []RouteLeg{buildRouteLeg("a", LegDebit, "BRL", fromCall), neither}, errs.ValidationFailed},
		{"single leg", []RouteLeg{buildRouteLeg("a", LegDebit, "BRL", fromCall)}, errs.ValidationFailed},
		{"share out of range", []RouteLeg{buildRouteLeg("a", LegDebit, "BRL", fromCall), buildRouteLeg("b", LegCredit, "BRL", RouteAmount{Source: RouteAmountShare, BasisPoints: 10001})}, errs.ValidationFailed},
		{"fixed without value", []RouteLeg{buildRouteLeg("a", LegDebit, "BRL", fixed(0)), buildRouteLeg("b", LegCredit, "BRL", fixed(0))}, errs.ValidationFailed},
		{"amount with value", []RouteLeg{buildRouteLeg("a", LegDebit, "BRL", RouteAmount{Source: RouteAmountFromCall, Value: 1}), buildRouteLeg("b", LegCredit, "BRL", fromCall)}, errs.ValidationFailed},
		{"unknown source", []RouteLeg{buildRouteLeg("a", LegDebit, "BRL", RouteAmount{Source: "percent"}), buildRouteLeg("b", LegCredit, "BRL", fromCall)}, errs.ValidationFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := NewRoute(ids.NewV7(), ids.NewV7(), "pix.out", RouteDraft{Legs: tc.legs}).Validate()
			if tc.want == (errs.Definition{}) {
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				return
			}
			if !errs.HasCode(err, tc.want) {
				t.Fatalf("err = %v, want %s", err, tc.want.Code)
			}
		})
	}
}

func TestRouteVersions(t *testing.T) {
	legs := []RouteLeg{buildRouteLeg("a", LegDebit, "BRL", fromCall), buildRouteLeg("b", LegCredit, "BRL", fromCall)}
	first := NewRoute(ids.NewV7(), ids.NewV7(), "pix.out", RouteDraft{Legs: legs, Description: "v1"})
	if first.Version != 1 || first.Status != RouteStatusActive {
		t.Fatalf("first = %+v", first)
	}
	inactive, changed := first.Deactivate(ids.NewV7())
	if !changed || inactive.Version != 2 || inactive.Status != RouteStatusInactive || inactive.Description != "v1" || len(inactive.Legs) != 2 {
		t.Fatalf("inactive = %+v", inactive)
	}
	if !errs.HasCode(inactive.CheckActive(), ErrRouteInactive) {
		t.Fatalf("inactive route is usable")
	}
	if same, changedAgain := inactive.Deactivate(ids.NewV7()); changedAgain || same.ID != inactive.ID {
		t.Fatalf("deactivating twice published a version")
	}
	third := inactive.PublishVersion(ids.NewV7(), RouteDraft{Legs: legs, Description: "v3"})
	if third.Version != 3 || third.Status != RouteStatusActive || third.Code != "pix.out" || third.LedgerID != first.LedgerID {
		t.Fatalf("third = %+v", third)
	}
}

func TestRouteLists(t *testing.T) {
	bank := ids.NewV7()
	legs := []RouteLeg{
		buildRouteLeg("payer", LegDebit, "BRL", fromCall),
		{Name: "bank", AccountID: bank, Direction: LegCredit, Asset: "BRL", Amount: fromCall},
		buildRouteLeg("payer", LegDebit, "USD", fromCall),
		{Name: "bank2", AccountID: bank, Direction: LegCredit, Asset: "USD", Amount: fromCall},
	}
	route := Route{Legs: legs}
	if got := route.ListFixedAccountIDs(); len(got) != 1 || got[0] != bank {
		t.Fatalf("accounts = %v", got)
	}
	if got := route.ListAssets(); len(got) != 2 || got[0] != "BRL" || got[1] != "USD" {
		t.Fatalf("assets = %v", got)
	}
	if got := route.ListAccountParams(); len(got) != 1 || got[0] != "payer" {
		t.Fatalf("params = %v", got)
	}
}
