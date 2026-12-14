//go:build integration

package invariants

import (
	"math/big"
	"math/rand/v2"
	"slices"
	"testing"

	catalogpg "github.com/kumi-labs/core-kura/internal/catalog/adapters/postgres"
	"github.com/kumi-labs/core-kura/internal/catalog/catalogapi"
	catalogcmd "github.com/kumi-labs/core-kura/internal/catalog/command"
	catalogdomain "github.com/kumi-labs/core-kura/internal/catalog/domain"
	feespg "github.com/kumi-labs/core-kura/internal/fees/adapters/postgres"
	feescmd "github.com/kumi-labs/core-kura/internal/fees/command"
	feesdomain "github.com/kumi-labs/core-kura/internal/fees/domain"
	"github.com/kumi-labs/core-kura/internal/ledger/command"
	"github.com/kumi-labs/core-kura/internal/ledger/domain"
	"github.com/kumi-labs/core-kura/internal/platform/bootstrap"
	"github.com/kumi-labs/kumi-core/go/clock"
	"github.com/kumi-labs/kumi-core/go/ids"
)

const (
	feeRounds     = 300
	feeRouteCode  = "prop.fees"
	feePayerParam = "payer"
	feePayerCount = 4
	feeRevenues   = 3
	feeFunding    = 400_000
)

type feeModel struct {
	pkg    *feesdomain.FeePackage
	used   map[ids.UUID]int64
	counts map[string]int
	fees   int
	waived int
	free   int
}

type feeBook struct {
	book
	payers     []account
	revenues   []account
	settlement account
}

func TestRandomFeePackagesSimulateExactlyWhatIsPosted(t *testing.T) {
	fb := createFeeBook(t)
	generator := ids.NewGenerator(clock.System())
	createFeeRoute(t, fb, generator)
	feeStore := feespg.NewStore(appDB, catalogpg.NewPostingRules())
	put := feescmd.NewPutFeePackage(feeStore, feeStore, feeStore, generator)
	deactivate := feescmd.NewDeactivateFeePackage(feeStore, feeStore, feeStore, generator)
	postingStore := bootstrap.NewPostingStore(appDB)
	uc := command.NewCreateTransaction(postingStore, clock.System())
	simulate := command.NewSimulateFees(postingStore, clock.System())
	for _, payer := range fb.payers {
		fund(t, uc, fb.book, payer, feeFunding)
	}
	rng := rand.New(rand.NewPCG(readSeed(t), 25))
	model := feeModel{used: map[ids.UUID]int64{}, counts: map[string]int{}}

	for round := range feeRounds {
		switch roll := rng.IntN(15); {
		case model.pkg == nil || roll == 0:
			model.publish(t, fb, put, buildRandomFeeDraft(rng, fb))
		case roll == 1:
			model.deactivate(t, round, fb, deactivate)
		case roll < 4:
			fund(t, uc, fb.book, fb.payers[rng.IntN(len(fb.payers))], feeFunding/4)
		default:
			model.simulateAndPost(t, round, rng, fb, simulate, uc)
		}
	}
	t.Logf("outcomes %v, fee legs %d, waived %d, free %d", model.counts, model.fees, model.waived, model.free)
	if model.counts[""] == 0 || model.counts[string(domain.ErrInsufficientFunds.Code)] == 0 || model.fees == 0 || model.waived == 0 || model.free == 0 {
		t.Fatalf("generator did not cover charged fees, insufficient funds, exemptions and free postings")
	}
	checkInvariants(t, tenantA)
}

func createFeeBook(t *testing.T) feeBook {
	t.Helper()
	specs := make([]account, feePayerCount+feeRevenues+1)
	b := createBook(t, tenantA, specs, propertyAssets...)
	return feeBook{
		book:       b,
		payers:     b.accounts[:feePayerCount],
		revenues:   b.accounts[feePayerCount : feePayerCount+feeRevenues],
		settlement: b.accounts[feePayerCount+feeRevenues],
	}
}

func createFeeRoute(t *testing.T, fb feeBook, generator *ids.Generator) {
	t.Helper()
	store := catalogpg.NewStore(appDB)
	legs := []catalogapi.RouteLeg{
		{Name: "out", Direction: "debit", Asset: "BRL", BalanceKey: domain.DefaultBalanceKey, AccountParam: feePayerParam, Amount: catalogapi.RouteAmount{Source: catalogapi.RouteAmountFromCall}},
		{Name: "in", Direction: "credit", Asset: "BRL", BalanceKey: domain.DefaultBalanceKey, AccountID: fb.settlement.ID, Amount: catalogapi.RouteAmount{Source: catalogapi.RouteAmountFromCall}},
	}
	create := catalogcmd.NewCreateRoute(store, store, store, generator)
	if _, err := create.Execute(fb.context(), catalogcmd.CreateRouteInput{LedgerID: fb.ledgerID, Code: feeRouteCode, Draft: catalogdomain.RouteDraft{Legs: legs}}); err != nil {
		t.Fatalf("create route: %v", err)
	}
}

func buildRandomFeeDraft(rng *rand.Rand, fb feeBook) feesdomain.FeePackageDraft {
	draft := feesdomain.FeePackageDraft{Exemptions: feesdomain.Exemptions{FreePerMonth: int64(rng.IntN(3))}}
	if rng.IntN(2) == 0 {
		draft.Exemptions.AccountIDs = []ids.UUID{fb.payers[0].ID, fb.payers[rng.IntN(len(fb.payers))].ID}
	}
	for range 1 + rng.IntN(3) {
		fee := feesdomain.Fee{
			Name: "fee", Asset: "BRL",
			Debit:  feesdomain.FeeAccount{AccountParam: feePayerParam, BalanceKey: domain.DefaultBalanceKey},
			Credit: feesdomain.FeeAccount{AccountID: fb.revenues[rng.IntN(len(fb.revenues))].ID, BalanceKey: domain.DefaultBalanceKey},
		}
		from := int64(0)
		for range 1 + rng.IntN(4) {
			fee.Tiers = append(fee.Tiers, feesdomain.FeeTier{FromAmount: from, Fixed: rng.Int64N(300), BasisPoints: rng.Int64N(400)})
			from += 1 + rng.Int64N(20_000)
		}
		if rng.IntN(3) == 0 {
			fee.Minimum = 1 + rng.Int64N(200)
		}
		if rng.IntN(3) == 0 {
			fee.Maximum = fee.Minimum + rng.Int64N(1_000)
		}
		draft.Fees = append(draft.Fees, fee)
	}
	for i := range draft.Fees {
		draft.Fees[i].Name = string(rune('a'+i)) + "_fee"
	}
	return draft
}

func (m *feeModel) publish(t *testing.T, fb feeBook, put *feescmd.PutFeePackage, draft feesdomain.FeePackageDraft) {
	t.Helper()
	out, err := put.Execute(fb.context(), feescmd.PutFeePackageInput{LedgerID: fb.ledgerID, RouteCode: feeRouteCode, Draft: draft})
	if err != nil {
		t.Fatalf("put fee package: %v", err)
	}
	if m.pkg != nil && out.Package.Version != m.pkg.Version+1 {
		t.Fatalf("fee package version %d after %d", out.Package.Version, m.pkg.Version)
	}
	m.pkg = &out.Package
}

func (m *feeModel) deactivate(t *testing.T, round int, fb feeBook, deactivate *feescmd.DeactivateFeePackage) {
	t.Helper()
	want := m.pkg.Version
	if m.pkg.Status == feesdomain.FeePackageActive {
		want++
	}
	inactive, err := deactivate.Execute(fb.context(), feescmd.DeactivateFeePackageInput{LedgerID: fb.ledgerID, RouteCode: feeRouteCode})
	if err != nil || inactive.Status != feesdomain.FeePackageInactive || inactive.Version != want {
		t.Fatalf("round %d: deactivate fee package v%d: %+v, %v", round, m.pkg.Version, inactive, err)
	}
	m.pkg = &inactive
}

func (m *feeModel) simulateAndPost(t *testing.T, round int, rng *rand.Rand, fb feeBook, simulate *command.SimulateFees, uc *command.CreateTransaction) {
	t.Helper()
	payer := fb.payers[rng.IntN(len(fb.payers))]
	amount := m.pickAmount(rng)
	call := &domain.RouteCall{Code: feeRouteCode, Amount: amount, Accounts: map[string]ids.UUID{feePayerParam: payer.ID}}

	simulated, simErr := simulate.Execute(fb.context(), command.SimulateFeesInput{Posting: domain.Posting{LedgerID: fb.ledgerID, Route: call}})
	if simErr != nil {
		t.Fatalf("round %d: simulate %d: %v", round, amount, simErr)
	}
	want := m.expectLegs(payer.ID, amount)
	if got := listFeeLegs(simulated.Legs); !slices.Equal(got, want) {
		t.Fatalf("round %d amount %d: simulated fee legs %+v, model %+v", round, amount, got, want)
	}

	posted, postErr := uc.Execute(fb.context(), command.CreateTransactionInput{
		IdempotencyKey: ids.NewV7().String(), Posting: domain.Posting{LedgerID: fb.ledgerID, Route: call},
	})
	m.counts[string(errorDefinition(postErr).Code)]++
	if postErr != nil {
		if errorDefinition(postErr).Code != domain.ErrInsufficientFunds.Code {
			t.Fatalf("round %d: unexpected error %v", round, postErr)
		}
		return
	}
	if got := listFeeEntries(posted.Transaction.Entries); !slices.Equal(got, want) {
		t.Fatalf("round %d amount %d: posted fee entries %+v, simulated %+v", round, amount, got, want)
	}
	m.fees += len(want) / 2
	m.recordUsage(payer.ID)
}

func (m *feeModel) pickAmount(rng *rand.Rand) int64 {
	if m.pkg != nil && len(m.pkg.Fees) > 0 && rng.IntN(3) == 0 {
		tiers := m.pkg.Fees[rng.IntN(len(m.pkg.Fees))].Tiers
		return max(1, tiers[rng.IntN(len(tiers))].FromAmount+rng.Int64N(3)-1)
	}
	if rng.IntN(8) == 0 {
		return feeFunding/2 + rng.Int64N(feeFunding)
	}
	return 1 + rng.Int64N(60_000)
}

func (m *feeModel) expectLegs(payer ids.UUID, amount int64) []domain.Leg {
	if m.pkg == nil || m.pkg.Status != feesdomain.FeePackageActive {
		return nil
	}
	if slices.Contains(m.pkg.Exemptions.AccountIDs, payer) {
		m.waived++
		return nil
	}
	if m.used[payer] < m.pkg.Exemptions.FreePerMonth {
		m.free++
		return nil
	}
	var legs []domain.Leg
	for _, fee := range m.pkg.Fees {
		value := computeModelFee(fee, amount)
		if value == 0 {
			continue
		}
		legs = append(legs,
			domain.Leg{AccountID: payer, Kind: domain.EntryKindFee, Direction: domain.DirectionDebit, Amount: value, Asset: "BRL", BalanceKey: domain.DefaultBalanceKey},
			domain.Leg{AccountID: fee.Credit.AccountID, Kind: domain.EntryKindFee, Direction: domain.DirectionCredit, Amount: value, Asset: "BRL", BalanceKey: domain.DefaultBalanceKey},
		)
	}
	return legs
}

func (m *feeModel) recordUsage(payer ids.UUID) {
	if m.pkg != nil && m.pkg.Status == feesdomain.FeePackageActive && m.pkg.Exemptions.FreePerMonth > 0 && !slices.Contains(m.pkg.Exemptions.AccountIDs, payer) {
		m.used[payer]++
	}
}

func computeModelFee(fee feesdomain.Fee, amount int64) int64 {
	tier := fee.Tiers[0]
	for _, candidate := range fee.Tiers {
		if candidate.FromAmount <= amount {
			tier = candidate
		}
	}
	product := new(big.Int).Mul(big.NewInt(amount), big.NewInt(tier.BasisPoints))
	quotient, remainder := new(big.Int).QuoRem(product, big.NewInt(10_000), new(big.Int))
	if remainder.Int64()*2 >= 10_000 {
		quotient.Add(quotient, big.NewInt(1))
	}
	value := quotient.Int64() + tier.Fixed
	if fee.Minimum > 0 {
		value = max(value, fee.Minimum)
	}
	if fee.Maximum > 0 {
		value = min(value, fee.Maximum)
	}
	return value
}

func listFeeLegs(legs []domain.Leg) []domain.Leg {
	var out []domain.Leg
	for _, leg := range legs {
		if leg.Kind == domain.EntryKindFee {
			out = append(out, leg)
		}
	}
	return out
}

func listFeeEntries(entries []domain.Entry) []domain.Leg {
	var out []domain.Leg
	for _, e := range entries {
		if e.Kind == domain.EntryKindFee {
			out = append(out, domain.Leg{AccountID: e.AccountID, Kind: e.Kind, Direction: e.Direction, Amount: e.Amount, Asset: e.Asset, BalanceKey: e.BalanceKey})
		}
	}
	return out
}
