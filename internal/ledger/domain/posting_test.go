package domain

import (
	"math"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/money"

	"github.com/kumi-blocks/kura/internal/catalog/catalogapi"
)

func buildLeg(account ids.UUID, direction Direction, amount int64, asset string) Leg {
	return Leg{AccountID: account, Direction: direction, Amount: amount, Asset: money.Asset(asset), BalanceKey: DefaultBalanceKey}
}

func TestPostingValidate(t *testing.T) {
	a, b := ids.NewV7(), ids.NewV7()
	tests := []struct {
		name string
		legs []Leg
		want errs.Definition
	}{
		{"balanced", []Leg{buildLeg(a, DirectionDebit, 10, "BRL"), buildLeg(b, DirectionCredit, 10, "BRL")}, errs.Definition{}},
		{"balanced per asset", []Leg{
			buildLeg(a, DirectionDebit, 10, "BRL"), buildLeg(b, DirectionCredit, 10, "BRL"),
			buildLeg(a, DirectionCredit, 3, "USD"), buildLeg(b, DirectionDebit, 3, "USD"),
		}, errs.Definition{}},
		{"unbalanced", []Leg{buildLeg(a, DirectionDebit, 10, "BRL"), buildLeg(b, DirectionCredit, 9, "BRL")}, ErrUnbalancedTransaction},
		{"balanced in total but not per asset", []Leg{buildLeg(a, DirectionDebit, 10, "BRL"), buildLeg(b, DirectionCredit, 10, "USD")}, ErrUnbalancedTransaction},
		{"single leg", []Leg{buildLeg(a, DirectionDebit, 10, "BRL")}, errs.ValidationFailed},
		{"zero amount", []Leg{buildLeg(a, DirectionDebit, 0, "BRL"), buildLeg(b, DirectionCredit, 0, "BRL")}, errs.ValidationFailed},
		{"overflow", []Leg{
			buildLeg(a, DirectionDebit, math.MaxInt64, "BRL"), buildLeg(a, DirectionDebit, 1, "BRL"),
			buildLeg(b, DirectionCredit, 1, "BRL"),
		}, ErrAmountOverflow},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Posting{Legs: tt.legs}.Validate()
			assertCode(t, err, tt.want)
		})
	}
}

func TestPostingValidateRefusesRoutes(t *testing.T) {
	a, b := ids.NewV7(), ids.NewV7()
	err := Posting{RouteCode: "pix_out", Legs: []Leg{buildLeg(a, DirectionDebit, 1, "BRL"), buildLeg(b, DirectionCredit, 1, "BRL")}}.Validate()
	assertCode(t, err, ErrUnknownRoute)
}

func TestListBalanceRefsSortsAndDeduplicates(t *testing.T) {
	a, b := ids.NewV7(), ids.NewV7()
	posting := Posting{Legs: []Leg{
		buildLeg(b, DirectionCredit, 1, "BRL"),
		buildLeg(a, DirectionDebit, 1, "USD"),
		buildLeg(a, DirectionDebit, 1, "BRL"),
		buildLeg(b, DirectionCredit, 1, "BRL"),
	}}
	refs := posting.ListBalanceRefs()
	if len(refs) != 3 {
		t.Fatalf("got %d refs, want 3", len(refs))
	}
	for i := 1; i < len(refs); i++ {
		if CompareBalanceRefs(refs[i-1], refs[i]) >= 0 {
			t.Fatalf("refs not strictly sorted: %v", refs)
		}
	}
	if got := posting.ListAccountIDs(); len(got) != 2 || got[0] != a {
		t.Fatalf("account ids = %v, want [%s %s]", got, a, b)
	}
}

func TestApplyLegFollowsNormalSide(t *testing.T) {
	account := ids.NewV7()
	tests := []struct {
		normal    Direction
		direction Direction
		want      int64
	}{
		{DirectionCredit, DirectionCredit, 110},
		{DirectionCredit, DirectionDebit, 90},
		{DirectionDebit, DirectionDebit, 110},
		{DirectionDebit, DirectionCredit, 90},
	}
	for _, tt := range tests {
		got, err := ApplyLeg(Balance{Posted: 100, Version: 4}, PostingAccount{NormalSide: tt.normal}, buildLeg(account, tt.direction, 10, "BRL"))
		if err != nil {
			t.Fatal(err)
		}
		if got.Posted != tt.want || got.Version != 5 {
			t.Fatalf("normal %s, leg %s: got posted %d version %d, want %d and 5", tt.normal, tt.direction, got.Posted, got.Version, tt.want)
		}
	}
}

func TestApplyLegOverflow(t *testing.T) {
	_, err := ApplyLeg(Balance{Posted: math.MaxInt64}, PostingAccount{NormalSide: DirectionCredit}, buildLeg(ids.NewV7(), DirectionCredit, 1, "BRL"))
	assertCode(t, err, ErrAmountOverflow)
	_, err = ApplyLeg(Balance{Posted: math.MinInt64 + 1}, PostingAccount{NormalSide: DirectionCredit}, buildLeg(ids.NewV7(), DirectionDebit, 2, "BRL"))
	assertCode(t, err, ErrAmountOverflow)
}

func TestCheckFloor(t *testing.T) {
	limit := int64(50)
	tests := []struct {
		name    string
		account PostingAccount
		before  Balance
		after   Balance
		want    errs.Definition
	}{
		{"positive stays", PostingAccount{}, Balance{Posted: 100}, Balance{Posted: 0}, errs.Definition{}},
		{"goes negative", PostingAccount{}, Balance{Posted: 100}, Balance{Posted: -1}, ErrInsufficientFunds},
		{"hold reduces available", PostingAccount{}, Balance{Posted: 100, OnHold: 30}, Balance{Posted: 20, OnHold: 30}, ErrInsufficientFunds},
		{"increase while negative", PostingAccount{}, Balance{Posted: -10}, Balance{Posted: -5}, errs.Definition{}},
		{"overdraft without limit", PostingAccount{AllowOverdraft: true}, Balance{Posted: 0}, Balance{Posted: -1000}, errs.Definition{}},
		{"within limit", PostingAccount{AllowOverdraft: true}, Balance{}, Balance{Posted: -50, OverdraftLimit: &limit}, errs.Definition{}},
		{"beyond limit", PostingAccount{AllowOverdraft: true}, Balance{}, Balance{Posted: -51, OverdraftLimit: &limit}, ErrInsufficientFunds},
		{"limit ignored without overdraft", PostingAccount{}, Balance{}, Balance{Posted: -1, OverdraftLimit: &limit}, ErrInsufficientFunds},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertCode(t, tt.after.CheckFloor(tt.account, tt.before), tt.want)
		})
	}
}

func TestCheckOpen(t *testing.T) {
	assertCode(t, PostingAccount{Status: PostingAccountActive}.CheckOpen(), errs.Definition{})
	assertCode(t, PostingAccount{Status: PostingAccountBlocked}.CheckOpen(), catalogapi.ErrAccountBlocked)
	assertCode(t, PostingAccount{Status: PostingAccountClosed}.CheckOpen(), catalogapi.ErrAccountClosed)
	if err := (PostingAccount{Status: "frozen"}).CheckOpen(); err == nil {
		t.Fatal("unknown status was accepted")
	}
}

func assertCode(t *testing.T, err error, want errs.Definition) {
	t.Helper()
	if want.Code == "" {
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		return
	}
	if !errs.HasCode(err, want) {
		t.Fatalf("got %v, want %s", err, want.Code)
	}
}
