package domain

import (
	"math"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/catalog/catalogapi"
)

func TestMeasureCommit(t *testing.T) {
	held, other := ids.NewV7(), ids.NewV7()
	hold := Hold{AccountID: held, Asset: "BRL", BalanceKey: DefaultBalanceKey, Amount: 100}
	creditNormal := PostingAccount{NormalSide: DirectionCredit}
	tests := []struct {
		name string
		legs []Leg
		want int64
		code errs.Definition
	}{
		{"total", []Leg{buildLeg(held, DirectionDebit, 100, "BRL"), buildLeg(other, DirectionCredit, 100, "BRL")}, 100, errs.Definition{}},
		{"partial in two legs", []Leg{buildLeg(held, DirectionDebit, 30, "BRL"), buildLeg(held, DirectionDebit, 20, "BRL"), buildLeg(other, DirectionCredit, 50, "BRL")}, 50, errs.Definition{}},
		{"credit to the held account is not counted", []Leg{buildLeg(held, DirectionDebit, 100, "BRL"), buildLeg(held, DirectionCredit, 5, "BRL")}, 100, errs.Definition{}},
		{"exceeds", []Leg{buildLeg(held, DirectionDebit, 101, "BRL"), buildLeg(other, DirectionCredit, 101, "BRL")}, 0, ErrCommitExceedsHold},
		{"other asset", []Leg{buildLeg(held, DirectionDebit, 1, "USD"), buildLeg(other, DirectionCredit, 1, "USD")}, 0, ErrAssetMismatch},
		{"other account", []Leg{buildLeg(other, DirectionDebit, 1, "BRL"), buildLeg(held, DirectionCredit, 1, "BRL")}, 0, errs.ValidationFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := hold.MeasureCommit(creditNormal, tt.legs)
			assertCode(t, err, tt.code)
			if got != tt.want {
				t.Fatalf("committed %d, want %d", got, tt.want)
			}
		})
	}
}

func TestMeasureCommitFollowsNormalSide(t *testing.T) {
	held, other := ids.NewV7(), ids.NewV7()
	hold := Hold{AccountID: held, Asset: "BRL", BalanceKey: DefaultBalanceKey, Amount: 100}
	got, err := hold.MeasureCommit(PostingAccount{NormalSide: DirectionDebit}, []Leg{buildLeg(held, DirectionCredit, 40, "BRL"), buildLeg(other, DirectionDebit, 40, "BRL")})
	if err != nil || got != 40 {
		t.Fatalf("got %d %v, want 40", got, err)
	}
}

func TestShiftOnHold(t *testing.T) {
	if _, err := (Balance{OnHold: math.MaxInt64}).ShiftOnHold(1); !errs.HasCode(err, ErrAmountOverflow) {
		t.Fatalf("got %v, want KURA-0013", err)
	}
	if _, err := (Balance{OnHold: 5}).ShiftOnHold(-6); err == nil {
		t.Fatal("released more than on hold")
	}
	got, err := Balance{OnHold: 5}.ShiftOnHold(-5)
	if err != nil || got.OnHold != 0 {
		t.Fatalf("got %+v %v", got, err)
	}
}

func TestHoldExpiryAndValidation(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	at := now.Add(time.Second)
	hold := Hold{ExpiresAt: &at}
	if hold.IsExpired(now) || !hold.IsExpired(at) || (Hold{}).IsExpired(now) {
		t.Fatal("expiry boundary is wrong")
	}
	assertCode(t, HoldRequest{Amount: 1, ExpiresAt: &now}.Validate(now), errs.ValidationFailed)
	assertCode(t, HoldRequest{Amount: 0}.Validate(now), errs.ValidationFailed)
	assertCode(t, HoldRequest{Amount: 1, ExpiresAt: &at}.Validate(now), errs.Definition{})
	assertCode(t, Hold{Status: HoldStatusCommitted}.CheckPending(), ErrHoldAlreadySettled)
}

func TestBindRoute(t *testing.T) {
	held, other := ids.NewV7(), ids.NewV7()
	hold := Hold{AccountID: held, Asset: "BRL", BalanceKey: DefaultBalanceKey, Amount: 100}
	creditNormal := PostingAccount{NormalSide: DirectionCredit}
	fee := catalogapi.RouteAmount{Source: catalogapi.RouteAmountFixed, Value: 2}
	pixOut := buildActiveRoute(
		buildParamLeg("payer", "debit", fromCall),
		buildParamLeg("settlement", "credit", fromCall),
		catalogapi.RouteLeg{Name: "fee", AccountParam: "payer", Direction: "debit", Asset: "BRL", BalanceKey: DefaultBalanceKey, Amount: fee},
		catalogapi.RouteLeg{Name: "revenue", AccountID: other, Direction: "credit", Asset: "BRL", BalanceKey: DefaultBalanceKey, Amount: fee},
	)
	tests := []struct {
		name     string
		route    catalogapi.Route
		accounts map[string]ids.UUID
		code     errs.Definition
	}{
		{"binds the payer", pixOut, map[string]ids.UUID{"settlement": other}, errs.Definition{}},
		{"payer given as the held account", pixOut, map[string]ids.UUID{"payer": held, "settlement": other}, errs.Definition{}},
		{"payer on another account", pixOut, map[string]ids.UUID{"payer": other, "settlement": other}, ErrRouteDoesNotConsumeHold},
		{"fixed debit on the held account", buildActiveRoute(
			catalogapi.RouteLeg{Name: "payer", AccountID: held, Direction: "debit", Asset: "BRL", BalanceKey: DefaultBalanceKey, Amount: fromCall},
			buildParamLeg("settlement", "credit", fromCall),
		), map[string]ids.UUID{"settlement": other}, errs.Definition{}},
		{"fixed debit on another account", buildActiveRoute(
			catalogapi.RouteLeg{Name: "payer", AccountID: other, Direction: "debit", Asset: "BRL", BalanceKey: DefaultBalanceKey, Amount: fromCall},
			buildParamLeg("settlement", "credit", fromCall),
		), nil, ErrRouteDoesNotConsumeHold},
		{"no debit leg", buildActiveRoute(
			buildParamLeg("payer", "credit", fromCall),
			buildParamLeg("settlement", "debit", fromCall),
		), map[string]ids.UUID{"payer": held, "settlement": other}, ErrRouteDoesNotConsumeHold},
		{"other balance key", buildActiveRoute(
			catalogapi.RouteLeg{Name: "payer", AccountParam: "payer", Direction: "debit", Asset: "BRL", BalanceKey: "cashback", Amount: fromCall},
			buildParamLeg("settlement", "credit", fromCall),
		), nil, ErrRouteDoesNotConsumeHold},
		{"other asset", buildActiveRoute(
			catalogapi.RouteLeg{Name: "payer", AccountParam: "payer", Direction: "debit", Asset: "USD", BalanceKey: DefaultBalanceKey, Amount: fromCall},
			catalogapi.RouteLeg{Name: "settlement", AccountParam: "settlement", Direction: "credit", Asset: "USD", BalanceKey: DefaultBalanceKey, Amount: fromCall},
		), nil, ErrRouteDoesNotConsumeHold},
		{"inactive", catalogapi.Route{Code: "pix.out", Status: "inactive", Legs: pixOut.Legs}, nil, catalogapi.ErrRouteInactive},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			call, err := hold.BindRoute(tt.route, creditNormal, RouteCall{Code: tt.route.Code, Amount: 50, Accounts: tt.accounts})
			assertCode(t, err, tt.code)
			if payer, ok := call.Accounts["payer"]; err == nil && ok && payer != held {
				t.Fatalf("payer bound to %s, want %s", payer, held)
			}
		})
	}
}

func TestMeasureRouteCommit(t *testing.T) {
	held, other := ids.NewV7(), ids.NewV7()
	hold := Hold{AccountID: held, Asset: "BRL", BalanceKey: DefaultBalanceKey, Amount: 100}
	creditNormal := PostingAccount{NormalSide: DirectionCredit}
	tests := []struct {
		name string
		legs []Leg
		want int64
		code errs.Definition
	}{
		{"principal and fee", []Leg{buildLeg(held, DirectionDebit, 95, "BRL"), buildLeg(held, DirectionDebit, 5, "BRL"), buildLeg(other, DirectionCredit, 100, "BRL")}, 100, errs.Definition{}},
		{"fee from another account", []Leg{buildLeg(held, DirectionDebit, 60, "BRL"), buildLeg(other, DirectionDebit, 5, "BRL"), buildLeg(other, DirectionCredit, 65, "BRL")}, 60, errs.Definition{}},
		{"exceeds", []Leg{buildLeg(held, DirectionDebit, 100, "BRL"), buildLeg(held, DirectionDebit, 1, "BRL"), buildLeg(other, DirectionCredit, 101, "BRL")}, 0, ErrCommitExceedsHold},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := hold.MeasureRouteCommit(creditNormal, tt.legs)
			assertCode(t, err, tt.code)
			if got != tt.want {
				t.Fatalf("committed %d, want %d", got, tt.want)
			}
		})
	}
}
