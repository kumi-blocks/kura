package domain

import (
	"slices"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/catalog/catalogapi"
)

func TestValidateReportsEveryInvalidField(t *testing.T) {
	bad := buildFee("pix", 100)
	bad.Debit = FeeAccount{AccountID: ids.NewV7(), AccountParam: "payer"}
	bad.Tiers = []FeeTier{{FromAmount: 10, Fixed: -1}, {FromAmount: 10, BasisPoints: 10001}}
	bad.Minimum, bad.Maximum = 50, 40
	pkg := buildPackage(bad, buildFee("pix", 1))
	pkg.Exemptions.FreePerMonth = MaxFreePerMonth + 1

	err := pkg.Validate()
	e, ok := errs.As(err)
	if !ok || e.Code() != errs.ValidationFailed.Code {
		t.Fatalf("err = %v", err)
	}
	fields := make([]string, 0, len(e.Fields()))
	for _, field := range e.Fields() {
		fields = append(fields, field.Field)
	}
	want := []string{
		"fees[0].debit", "fees[0].maximum", "fees[0].tiers[0].fixed", "fees[0].tiers[0].from_amount",
		"fees[0].tiers[1].basis_points", "fees[0].tiers[1].from_amount", "fees[1].name", "exemptions.free_per_month",
	}
	if !slices.Equal(fields, want) {
		t.Fatalf("fields = %v\nwant     %v", fields, want)
	}
}

func TestValidateAcceptsAWellFormedPackage(t *testing.T) {
	fee := buildFee("pix", 50)
	fee.Tiers = append(fee.Tiers, FeeTier{FromAmount: 1000, BasisPoints: 100})
	fee.Minimum, fee.Maximum = 10, 10
	if err := buildPackage(fee).Validate(); err != nil {
		t.Fatal(err)
	}
	if err := buildPackage().Validate(); err == nil {
		t.Fatal("a package without fees is valid")
	}
}

func TestCheckRouteRefusesParametersTheRouteDoesNotHave(t *testing.T) {
	route := catalogapi.Route{Code: "pix.out", Version: 3, Legs: []catalogapi.RouteLeg{{AccountParam: "payer"}, {AccountID: ids.NewV7()}}}
	pkg := buildPackage(buildFee("pix", 100))
	if err := pkg.CheckRoute(route); err != nil {
		t.Fatal(err)
	}
	pkg.Fees[0].Credit = FeeAccount{AccountParam: "receiver"}
	if err := pkg.CheckRoute(route); !errs.HasCode(err, ErrFeePackageMismatch) {
		t.Fatalf("err = %v", err)
	}
}

func TestVersionsAreImmutableRows(t *testing.T) {
	first := buildPackage(buildFee("pix", 100))
	second := first.PublishVersion(ids.NewV7(), FeePackageDraft{Fees: []Fee{buildFee("pix", 200)}})
	if second.Version != 2 || second.ID == first.ID || !second.IsActive() || first.Fees[0].Tiers[0].Fixed != 100 {
		t.Fatalf("second = %+v", second)
	}
	inactive, changed := second.Deactivate(ids.NewV7())
	if !changed || inactive.Version != 3 || inactive.IsActive() || inactive.CountsUsage() {
		t.Fatalf("inactive = %+v", inactive)
	}
	if again, changed := inactive.Deactivate(ids.NewV7()); changed || again.ID != inactive.ID {
		t.Fatalf("deactivating twice changed it")
	}
	if got := first.BuildAggregateID(); got != first.LedgerID.String()+"/pix.out" {
		t.Fatalf("aggregate id = %s", got)
	}
	if got := buildPackage(buildFee("a", 1), buildFee("b", 1)).ListAssets(); !slices.Equal(got, []string{"BRL"}) {
		t.Fatalf("assets = %v", got)
	}
}
