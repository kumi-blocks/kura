package domain

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

func TestComputeAmountPicksTheTierAndRoundsHalfUp(t *testing.T) {
	fee := Fee{Tiers: []FeeTier{{FromAmount: 0, Fixed: 50}, {FromAmount: 1000, BasisPoints: 150}, {FromAmount: 100000, Fixed: 10, BasisPoints: 100}}}
	tests := []struct {
		amount, want int64
	}{
		{1, 50},
		{999, 50},
		{1000, 15},
		{1033, 15},
		{1034, 16},
		{1100, 17},
		{99999, 1500},
		{100000, 1010},
		{100049, 1010},
		{100050, 1011},
	}
	for _, tt := range tests {
		got, err := fee.ComputeAmount(tt.amount)
		if err != nil || got != tt.want {
			t.Errorf("ComputeAmount(%d) = %d, %v; want %d", tt.amount, got, err, tt.want)
		}
	}
}

func TestComputeAmountClampsToMinimumAndMaximum(t *testing.T) {
	fee := Fee{Tiers: []FeeTier{{BasisPoints: 100}}, Minimum: 20, Maximum: 500}
	tests := []struct {
		amount, want int64
	}{
		{1, 20},
		{1999, 20},
		{2000, 20},
		{2100, 21},
		{50000, 500},
		{50049, 500},
		{math.MaxInt64, 500},
	}
	for _, tt := range tests {
		if got, err := fee.ComputeAmount(tt.amount); err != nil || got != tt.want {
			t.Errorf("ComputeAmount(%d) = %d, %v; want %d", tt.amount, got, err, tt.want)
		}
	}
}

func TestComputeAmountRefusesAFeeBeyond64Bits(t *testing.T) {
	fee := Fee{Tiers: []FeeTier{{Fixed: math.MaxInt64, BasisPoints: 1}}}
	if _, err := fee.ComputeAmount(10000); !errors.Is(err, ErrFeeOverflow) {
		t.Fatalf("err = %v", err)
	}
}

func buildPackage(fees ...Fee) FeePackage {
	return NewFeePackage(ids.NewV7(), ids.NewV7(), "pix.out", FeePackageDraft{Fees: fees})
}

func buildFee(name string, fixed int64) Fee {
	return Fee{
		Name: name, Asset: "BRL",
		Debit:  FeeAccount{AccountParam: "payer", BalanceKey: DefaultBalanceKey},
		Credit: FeeAccount{AccountID: ids.NewV7(), BalanceKey: DefaultBalanceKey},
		Tiers:  []FeeTier{{Fixed: fixed}},
	}
}

func TestAssessBuildsDebitAndCreditLegsPerFee(t *testing.T) {
	payer := ids.NewV7()
	pkg := buildPackage(buildFee("pix", 100), buildFee("zero", 0), buildFee("iof", 7))
	got, err := pkg.Assess(5000, map[string]ids.UUID{"payer": payer}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != 1 || len(got.Legs) != 4 || got.Counted != nil {
		t.Fatalf("assessment = %+v", got)
	}
	want := []FeeLeg{
		{AccountID: payer, Direction: LegDebit, Amount: 100, Asset: "BRL", BalanceKey: DefaultBalanceKey},
		{AccountID: pkg.Fees[0].Credit.AccountID, Direction: LegCredit, Amount: 100, Asset: "BRL", BalanceKey: DefaultBalanceKey},
		{AccountID: payer, Direction: LegDebit, Amount: 7, Asset: "BRL", BalanceKey: DefaultBalanceKey},
		{AccountID: pkg.Fees[2].Credit.AccountID, Direction: LegCredit, Amount: 7, Asset: "BRL", BalanceKey: DefaultBalanceKey},
	}
	for i := range want {
		if got.Legs[i] != want[i] {
			t.Fatalf("legs[%d] = %+v, want %+v", i, got.Legs[i], want[i])
		}
	}
}

func TestAssessWaivesExemptAccountsAndHolders(t *testing.T) {
	exemptAccount, holderAccount, other, holder := ids.NewV7(), ids.NewV7(), ids.NewV7(), ids.NewV7()
	pkg := buildPackage(buildFee("pix", 100))
	pkg.Exemptions = Exemptions{AccountIDs: []ids.UUID{exemptAccount}, HolderIDs: []ids.UUID{holder}}
	payers := map[ids.UUID]Payer{holderAccount: {HolderID: holder}}
	for payer, wantLegs := range map[ids.UUID]int{exemptAccount: 0, holderAccount: 0, other: 2} {
		got, err := pkg.Assess(5000, map[string]ids.UUID{"payer": payer}, payers)
		if err != nil || len(got.Legs) != wantLegs {
			t.Fatalf("payer %s: legs = %d, err %v; want %d", payer, len(got.Legs), err, wantLegs)
		}
	}
}

func TestAssessGivesTheFirstPostingsOfTheMonthFree(t *testing.T) {
	payer, exempt := ids.NewV7(), ids.NewV7()
	pkg := buildPackage(buildFee("pix", 100), buildFee("iof", 3))
	pkg.Exemptions = Exemptions{AccountIDs: []ids.UUID{exempt}, FreePerMonth: 2}
	accounts := map[string]ids.UUID{"payer": payer}
	for used, wantLegs := range []int{0, 0, 4, 4} {
		got, err := pkg.Assess(5000, accounts, map[ids.UUID]Payer{payer: {UsedThisMonth: int64(used)}})
		if err != nil || len(got.Legs) != wantLegs || len(got.Counted) != 1 || got.Counted[0] != payer {
			t.Fatalf("used %d: %+v, %v", used, got, err)
		}
	}
	got, err := pkg.Assess(5000, map[string]ids.UUID{"payer": exempt}, nil)
	if err != nil || len(got.Legs) != 0 || len(got.Counted) != 0 {
		t.Fatalf("an exempt account counts: %+v, %v", got, err)
	}
}

func TestAssessOfAnInactivePackageChargesNothing(t *testing.T) {
	pkg, _ := buildPackage(buildFee("pix", 100)).Deactivate(ids.NewV7())
	got, err := pkg.Assess(5000, map[string]ids.UUID{}, nil)
	if err != nil || got.Version != 0 || len(got.Legs) != 0 {
		t.Fatalf("assessment = %+v, %v", got, err)
	}
}

func TestAssessRefusesAParameterTheCallDoesNotHave(t *testing.T) {
	pkg := buildPackage(buildFee("pix", 100))
	if _, err := pkg.Assess(5000, map[string]ids.UUID{"receiver": ids.NewV7()}, nil); !errs.HasCode(err, ErrFeePackageMismatch) {
		t.Fatalf("err = %v", err)
	}
	if _, err := pkg.ListDebitAccountIDs(map[string]ids.UUID{}); !errs.HasCode(err, ErrFeePackageMismatch) {
		t.Fatalf("err = %v", err)
	}
}

func TestStartMonthIsTheFirstInstantOfTheUTCMonth(t *testing.T) {
	at := time.Date(2026, 12, 31, 23, 30, 0, 0, time.FixedZone("BRT", -3*3600))
	if got := StartMonth(at); !got.Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("StartMonth = %s", got)
	}
}
