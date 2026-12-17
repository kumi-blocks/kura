//go:build integration

package invariants

import (
	"context"
	"fmt"
	"math/big"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	catalogpg "github.com/kumi-blocks/kura/internal/catalog/adapters/postgres"
	"github.com/kumi-blocks/kura/internal/catalog/catalogapi"
	catalogcmd "github.com/kumi-blocks/kura/internal/catalog/command"
	catalogdomain "github.com/kumi-blocks/kura/internal/catalog/domain"
	"github.com/kumi-blocks/kura/internal/ledger/command"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/money"
)

const (
	routeRounds      = 400
	routeParamCount  = 4
	maxRouteLegs     = 100
	cashbackKey      = "cashback"
	smallAmountLimit = 60
)

type twinBook struct {
	book
	routeSide []account
	twinOf    map[ids.UUID]ids.UUID
}

type routeCatalog struct {
	create *catalogcmd.CreateRoute
	update *catalogcmd.UpdateRoute
	codes  []string
	legs   map[string][][]catalogapi.RouteLeg
}

type routeOutcomes struct {
	counts        map[string]int
	pinned        int
	roundedShares int
}

func TestRoutePostingsEqualManualPostingsOnTwinAccounts(t *testing.T) {
	limit := int64(500)
	specs := []account{
		{}, {}, {NormalSide: domain.DirectionDebit},
		{AllowOverdraft: true}, {AllowOverdraft: true, OverdraftLimit: &limit},
		{NormalSide: domain.DirectionDebit, AllowOverdraft: true}, {AllowOverdraft: true}, {NormalSide: domain.DirectionDebit},
	}
	tb := createTwinBook(t, specs)
	store := catalogpg.NewStore(appDB)
	generator := ids.NewGenerator(clock.System())
	routes := &routeCatalog{
		create: catalogcmd.NewCreateRoute(store, store, store, generator),
		update: catalogcmd.NewUpdateRoute(store, store, store, generator),
		legs:   map[string][][]catalogapi.RouteLeg{},
	}
	uc := newUseCase()
	rng := rand.New(rand.NewPCG(readSeed(t), 24))
	outcomes := routeOutcomes{counts: map[string]int{}}

	for round := range routeRounds {
		switch roll := rng.IntN(20); {
		case len(routes.codes) == 0 || roll == 0:
			routes.createRandom(t, tb, rng)
		case roll == 1:
			routes.updateRandom(t, tb, rng)
		default:
			postRouteAndManual(t, round, rng, uc, tb, routes, &outcomes)
		}
	}
	t.Logf("routes %d, outcomes %v, pinned %d, rounded shares %d", len(routes.codes), outcomes.counts, outcomes.pinned, outcomes.roundedShares)
	if outcomes.counts[""] == 0 || outcomes.counts[string(domain.ErrInsufficientFunds.Code)] == 0 || outcomes.pinned == 0 || outcomes.roundedShares == 0 {
		t.Fatalf("generator did not cover success, insufficient funds, pinned versions and rounded shares")
	}
	compareTwinOperations(t, tb)
	checkInvariants(t, tenantA)
}

func createTwinBook(t *testing.T, specs []account) twinBook {
	t.Helper()
	b := createBook(t, tenantA, append(slices.Clone(specs), specs...), propertyAssets...)
	tb := twinBook{book: b, routeSide: b.accounts[:len(specs)], twinOf: map[ids.UUID]ids.UUID{}}
	for i, a := range tb.routeSide {
		tb.twinOf[a.ID] = b.accounts[len(specs)+i].ID
	}
	return tb
}

func (r *routeCatalog) createRandom(t *testing.T, tb twinBook, rng *rand.Rand) {
	t.Helper()
	code := fmt.Sprintf("prop.r%d", len(r.codes))
	legs := buildRandomRouteLegs(rng, tb)
	_, err := r.create.Execute(tb.context(), catalogcmd.CreateRouteInput{LedgerID: tb.ledgerID, Code: code, Draft: catalogdomain.RouteDraft{Legs: legs}})
	if err != nil {
		t.Fatalf("create route %s: %v", code, err)
	}
	r.codes = append(r.codes, code)
	r.legs[code] = [][]catalogapi.RouteLeg{legs}
}

func (r *routeCatalog) updateRandom(t *testing.T, tb twinBook, rng *rand.Rand) {
	t.Helper()
	code := r.codes[rng.IntN(len(r.codes))]
	legs := buildRandomRouteLegs(rng, tb)
	route, err := r.update.Execute(tb.context(), catalogcmd.UpdateRouteInput{LedgerID: tb.ledgerID, Code: code, Draft: catalogdomain.RouteDraft{Legs: legs}})
	if err != nil {
		t.Fatalf("update route %s: %v", code, err)
	}
	r.legs[code] = append(r.legs[code], legs)
	if route.Version != int64(len(r.legs[code])) {
		t.Fatalf("route %s is at version %d, want %d", code, route.Version, len(r.legs[code]))
	}
}

func buildRandomRouteLegs(rng *rand.Rand, tb twinBook) []catalogapi.RouteLeg {
	var legs []catalogapi.RouteLeg
	add := func(asset money.Asset, direction catalogapi.LegDirection, amount catalogapi.RouteAmount) {
		leg := catalogapi.RouteLeg{
			Name: fmt.Sprintf("leg_%d", len(legs)), Direction: direction, Asset: string(asset),
			BalanceKey: domain.DefaultBalanceKey, Amount: amount,
		}
		if rng.IntN(4) == 0 {
			leg.BalanceKey = cashbackKey
		}
		if rng.IntN(3) == 0 {
			leg.AccountID = tb.routeSide[rng.IntN(len(tb.routeSide))].ID
		} else {
			leg.AccountParam = fmt.Sprintf("p%d", rng.IntN(routeParamCount))
		}
		legs = append(legs, leg)
	}
	for _, asset := range pickAssets(rng) {
		addBalancedAssetLegs(rng, func(direction catalogapi.LegDirection, amount catalogapi.RouteAmount) { add(asset, direction, amount) })
	}
	if len(legs) > maxRouteLegs {
		return buildRandomRouteLegs(rng, tb)
	}
	rng.Shuffle(len(legs), func(i, j int) { legs[i], legs[j] = legs[j], legs[i] })
	return legs
}

func addBalancedAssetLegs(rng *rand.Rand, add func(catalogapi.LegDirection, catalogapi.RouteAmount)) {
	coefficient := int64(catalogapi.FullShareBasisPoints * (1 + rng.IntN(2)))
	fixed := int64(0)
	if rng.IntN(3) == 0 {
		fixed = 1 + rng.Int64N(400)
	}
	for _, direction := range []catalogapi.LegDirection{"debit", "credit"} {
		addCoefficientLegs(rng, coefficient, func(amount catalogapi.RouteAmount) { add(direction, amount) })
		if fixed == 0 {
			continue
		}
		for _, part := range splitAmount(rng, fixed, 1+rng.IntN(2)) {
			add(direction, catalogapi.RouteAmount{Source: catalogapi.RouteAmountFixed, Value: part})
		}
	}
}

func addCoefficientLegs(rng *rand.Rand, coefficient int64, add func(catalogapi.RouteAmount)) {
	for remaining := coefficient; remaining > 0; {
		if remaining >= catalogapi.FullShareBasisPoints && rng.IntN(3) == 0 {
			add(catalogapi.RouteAmount{Source: catalogapi.RouteAmountFromCall})
			remaining -= catalogapi.FullShareBasisPoints
			continue
		}
		basisPoints := 1 + rng.Int64N(min(remaining, catalogapi.FullShareBasisPoints))
		if rng.IntN(3) == 0 {
			basisPoints = min(remaining, catalogapi.FullShareBasisPoints)
		}
		add(catalogapi.RouteAmount{Source: catalogapi.RouteAmountShare, BasisPoints: basisPoints})
		remaining -= basisPoints
	}
}

func postRouteAndManual(t *testing.T, round int, rng *rand.Rand, uc *command.CreateTransaction, tb twinBook, routes *routeCatalog, outcomes *routeOutcomes) {
	t.Helper()
	code := routes.codes[rng.IntN(len(routes.codes))]
	versions := routes.legs[code]
	version, pinned := int64(len(versions)), int64(0)
	if len(versions) > 1 && rng.IntN(3) == 0 {
		pinned = 1 + rng.Int64N(int64(len(versions)))
		version = pinned
		outcomes.pinned++
	}
	amount := 1 + rng.Int64N(smallAmountLimit)
	if rng.IntN(3) == 0 {
		amount = 1 + rng.Int64N(5_000)
	}
	call := &domain.RouteCall{Code: code, Version: pinned, Amount: amount, Accounts: map[string]ids.UUID{}}
	for _, leg := range versions[version-1] {
		if leg.AccountParam != "" {
			call.Accounts[leg.AccountParam] = tb.routeSide[rng.IntN(len(tb.routeSide))].ID
		}
	}
	manualLegs, rounded := expandRoute(versions[version-1], amount, call.Accounts, tb.twinOf)
	if rounded {
		outcomes.roundedShares++
	}

	byRoute, routeErr := uc.Execute(tb.context(), command.CreateTransactionInput{
		IdempotencyKey: ids.NewV7().String(), Posting: domain.Posting{LedgerID: tb.ledgerID, Route: call},
	})
	manual, manualErr := uc.Execute(tb.context(), command.CreateTransactionInput{
		IdempotencyKey: ids.NewV7().String(), Posting: domain.Posting{LedgerID: tb.ledgerID, Legs: manualLegs},
	})
	routeCode, manualCode := errorDefinition(routeErr).Code, errorDefinition(manualErr).Code
	if routeCode != manualCode {
		t.Fatalf("round %d: route %s v%d amount %d: by route %v, manual %v", round, code, version, amount, routeErr, manualErr)
	}
	outcomes.counts[string(routeCode)]++
	if routeErr != nil {
		if _, ok := errs.As(routeErr); !ok {
			t.Fatalf("round %d: unexpected error %v", round, routeErr)
		}
		return
	}
	compareTwinTransactions(t, round, tb, version, byRoute.Transaction, manual.Transaction)
}

func expandRoute(legs []catalogapi.RouteLeg, amount int64, accounts map[string]ids.UUID, twinOf map[ids.UUID]ids.UUID) ([]domain.Leg, bool) {
	type side struct {
		asset     string
		direction catalogapi.LegDirection
	}
	floorShare := func(basisPoints int64) *big.Int {
		product := new(big.Int).Mul(big.NewInt(amount), big.NewInt(basisPoints))
		return product.Quo(product, big.NewInt(catalogapi.FullShareBasisPoints))
	}
	sideBasisPoints, lastShare := map[side]int64{}, map[side]int{}
	for i, leg := range legs {
		if leg.Amount.Source == catalogapi.RouteAmountShare {
			s := side{leg.Asset, leg.Direction}
			sideBasisPoints[s] += leg.Amount.BasisPoints
			lastShare[s] = i
		}
	}
	taken := map[side]*big.Int{}
	rounded := false
	var out []domain.Leg
	for i, leg := range legs {
		value := big.NewInt(amount)
		switch leg.Amount.Source {
		case catalogapi.RouteAmountFixed:
			value = big.NewInt(leg.Amount.Value)
		case catalogapi.RouteAmountShare:
			s := side{leg.Asset, leg.Direction}
			if taken[s] == nil {
				taken[s] = new(big.Int)
			}
			value = floorShare(leg.Amount.BasisPoints)
			if lastShare[s] == i {
				value = new(big.Int).Sub(floorShare(sideBasisPoints[s]), taken[s])
				rounded = rounded || value.Cmp(floorShare(leg.Amount.BasisPoints)) != 0
			}
			taken[s].Add(taken[s], value)
		}
		if value.Sign() == 0 {
			continue
		}
		accountID := leg.AccountID
		if leg.AccountParam != "" {
			accountID = accounts[leg.AccountParam]
		}
		out = append(out, domain.Leg{
			AccountID: twinOf[accountID], Direction: domain.Direction(leg.Direction), Amount: value.Int64(),
			Asset: money.Asset(leg.Asset), BalanceKey: leg.BalanceKey,
		})
	}
	return out, rounded
}

func compareTwinTransactions(t *testing.T, round int, tb twinBook, version int64, byRoute, manual domain.Transaction) {
	t.Helper()
	if byRoute.RouteVersion != version || byRoute.RouteCode == "" || manual.RouteCode != "" {
		t.Fatalf("round %d: route %q v%d, want v%d", round, byRoute.RouteCode, byRoute.RouteVersion, version)
	}
	if len(byRoute.Entries) != len(manual.Entries) {
		t.Fatalf("round %d: %d entries by route, %d manual", round, len(byRoute.Entries), len(manual.Entries))
	}
	for i, got := range byRoute.Entries {
		want := manual.Entries[i]
		got.ID, want.ID = ids.Nil, ids.Nil
		got.AccountID = tb.twinOf[got.AccountID]
		if got != want {
			t.Fatalf("round %d entry %d: by route %+v, manual %+v", round, i, got, want)
		}
	}
}

func compareTwinOperations(t *testing.T, tb twinBook) {
	t.Helper()
	for _, a := range tb.routeSide {
		got, want := readOperations(t, tb, a.ID), readOperations(t, tb, tb.twinOf[a.ID])
		if !slices.Equal(got, want) {
			t.Errorf("account %s: operations differ from its twin:\n%v\n%v", a.ID, got, want)
		}
	}
}

func readOperations(t *testing.T, tb twinBook, accountID ids.UUID) []string {
	t.Helper()
	var rows []string
	err := appDB.InTx(tb.context(), func(ctx context.Context, tx pgx.Tx) error {
		result, err := tx.Query(ctx, `SELECT asset_code, balance_key, posted_before, posted_after, on_hold_before, on_hold_after, balance_version
FROM operations WHERE account_id = $1 ORDER BY asset_code, balance_key, balance_version`, accountID)
		if err != nil {
			return err
		}
		rows, err = pgx.CollectRows(result, func(row pgx.CollectableRow) (string, error) {
			var asset, key string
			var postedBefore, postedAfter, onHoldBefore, onHoldAfter, version int64
			scanErr := row.Scan(&asset, &key, &postedBefore, &postedAfter, &onHoldBefore, &onHoldAfter, &version)
			return fmt.Sprintf("%s/%s v%d %d->%d hold %d->%d", asset, key, version, postedBefore, postedAfter, onHoldBefore, onHoldAfter), scanErr
		})
		return err
	})
	if err != nil {
		t.Fatalf("read operations of %s: %v", accountID, err)
	}
	return rows
}
