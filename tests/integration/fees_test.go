//go:build integration

package integration

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/kura/internal/errcodes"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"

	"github.com/kumi-blocks/kura/internal/catalog/catalogapi"
	"github.com/kumi-blocks/kura/internal/fees/feesapi"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
)

type feeAPI struct {
	*routeAPI
	settlement, revenue, funding apitypes.ID
}

type feeLeg struct {
	account   apitypes.ID
	kind      apitypes.EntryKind
	direction apitypes.Direction
	amount    string
	asset     string
	key       string
}

func newFeeAPI(t *testing.T) *feeAPI {
	t.Helper()
	api := newRouteAPI(t)
	pool, err := pgxpool.New(context.Background(), shared.appURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	db := postgres.NewDB(pool, postgres.WithSchema(productSchema, "ledger", "catalog", "holders"))
	logger := slog.New(slog.DiscardHandler)
	api.router = newRouter(t, sharedGate,
		bootstrap.NewCatalogRoutes(db, activeLicense{}, logger),
		bootstrap.NewHolderRoutes(db, logger),
		bootstrap.NewTransactionRoutes(db, logger),
		bootstrap.NewHoldRoutes(db, logger),
		bootstrap.NewFeeRoutes(db, logger),
	)
	f := &feeAPI{routeAPI: api, settlement: api.openAccount(false), revenue: api.openAccount(false), funding: api.openAccount(true)}
	f.expect(f.send(http.MethodPost, f.routesPath(""), apitypes.CreateRouteRequest{Code: "pix.out", Legs: []apitypes.RouteLeg{
		paramLeg("payer", "debit", callAmount), fixedLeg("settlement", f.settlement, callAmount),
	}}), http.StatusCreated, nil)
	return f
}

func (f *feeAPI) fund(account apitypes.ID, amount string) {
	f.t.Helper()
	legs := []apitypes.Leg{
		{AccountID: f.funding, Direction: "debit", Amount: amount, Asset: "BRL"},
		{AccountID: account, Direction: "credit", Amount: amount, Asset: "BRL"},
	}
	f.expect(f.postTransaction(ids.NewV7().String(), apitypes.CreateTransactionRequest{LedgerID: f.ledger.ID, Legs: &legs}), http.StatusCreated, nil)
}

func (f *feeAPI) openPayer(amount string) apitypes.ID {
	f.t.Helper()
	payer := f.openAccount(false)
	f.fund(payer, amount)
	return payer
}

func (f *feeAPI) feesPath(code, suffix string) string {
	return f.routesPath("/" + code + "/fees" + suffix)
}

func (f *feeAPI) putFees(code string, request apitypes.PutFeePackageRequest) catalogResponse {
	f.t.Helper()
	return f.send(http.MethodPut, f.feesPath(code, ""), request)
}

func (f *feeAPI) simulate(amount string, payer apitypes.ID) apitypes.FeeSimulation {
	f.t.Helper()
	var simulation apitypes.FeeSimulation
	accounts := apitypes.AccountsByParam{"payer": payer}
	f.expect(f.send(http.MethodPost, f.feesPath("pix.out", "/simulation"), apitypes.SimulateFeesRequest{Amount: amount, Accounts: &accounts}), http.StatusOK, &simulation)
	return simulation
}

func (f *feeAPI) payByRoute(key, code, amount string, payer apitypes.ID) catalogResponse {
	f.t.Helper()
	accounts := apitypes.AccountsByParam{"payer": payer}
	return f.postTransaction(key, apitypes.CreateTransactionRequest{LedgerID: f.ledger.ID, RouteCode: &code, Amount: &amount, Accounts: &accounts})
}

func (f *feeAPI) pay(amount string, payer apitypes.ID) apitypes.Transaction {
	f.t.Helper()
	var transaction apitypes.Transaction
	f.expect(f.payByRoute(ids.NewV7().String(), "pix.out", amount, payer), http.StatusCreated, &transaction)
	return transaction
}

func (f *feeAPI) readPosted(account apitypes.ID) int64 {
	f.t.Helper()
	var posted int64
	f.queryTenant(&posted, `SELECT COALESCE(sum(posted), 0) FROM balances WHERE account_id = $1 AND asset_code = 'BRL'`, account)
	return posted
}

func (f *feeAPI) expectPosted(want map[apitypes.ID]int64) {
	f.t.Helper()
	for account, posted := range want {
		if got := f.readPosted(account); got != posted {
			f.t.Fatalf("account %s has %d posted, want %d", account, got, posted)
		}
	}
}

func (f *feeAPI) readUsage(payer apitypes.ID) int64 {
	f.t.Helper()
	var used int64
	f.queryTenant(&used, `SELECT COALESCE(sum(used), 0) FROM fee_usage WHERE ledger_id = $1 AND account_id = $2`, f.ledger.ID, payer)
	return used
}

func buildFee(name string, credit apitypes.ID, tiers ...apitypes.FeeTier) apitypes.Fee {
	payer := "payer"
	return apitypes.Fee{Name: name, Asset: "BRL", Debit: apitypes.FeeAccount{AccountParam: &payer}, Credit: apitypes.FeeAccount{AccountID: &credit}, Tiers: tiers}
}

func buildTier(from, fixed string, basisPoints int32) apitypes.FeeTier {
	return apitypes.FeeTier{FromAmount: from, Fixed: &fixed, BasisPoints: &basisPoints}
}

func listEntryLegs(transaction apitypes.Transaction) []feeLeg {
	legs := make([]feeLeg, 0, len(transaction.Entries))
	for _, e := range transaction.Entries {
		legs = append(legs, feeLeg{e.AccountID, e.Kind, e.Direction, e.Amount, e.Asset, e.BalanceKey})
	}
	return legs
}

func listSimulatedLegs(simulation apitypes.FeeSimulation) []feeLeg {
	legs := make([]feeLeg, 0, len(simulation.Legs))
	for _, l := range simulation.Legs {
		legs = append(legs, feeLeg{l.AccountID, l.Kind, l.Direction, l.Amount, l.Asset, l.BalanceKey})
	}
	return legs
}

func readFeeCredit(transaction apitypes.Transaction, account apitypes.ID) string {
	for _, e := range transaction.Entries {
		if e.Kind == apitypes.EntryKindFee && e.Direction == "credit" && e.AccountID == account {
			return e.Amount
		}
	}
	return "0"
}

func expectSameLegs(t *testing.T, simulated, posted []feeLeg) {
	t.Helper()
	if len(simulated) != len(posted) {
		t.Fatalf("simulated %d legs, posted %d:\n%+v\n%+v", len(simulated), len(posted), simulated, posted)
	}
	for i := range simulated {
		if simulated[i] != posted[i] {
			t.Fatalf("leg %d: simulated %+v, posted %+v", i, simulated[i], posted[i])
		}
	}
}

func TestPixByRouteChargesItsFeeAtomicallyAndMatchesTheSimulation(t *testing.T) {
	f := newFeeAPI(t)
	payer := f.openPayer("100000")
	pixFee := buildFee("pix", f.revenue, buildTier("0", "50", 0), buildTier("100000", "0", 100))
	pixFee.Minimum, pixFee.Maximum = ptr("100"), ptr("1000")
	var created apitypes.FeePackage
	f.expect(f.putFees("pix.out", apitypes.PutFeePackageRequest{Fees: []apitypes.Fee{pixFee}}), http.StatusCreated, &created)
	if created.Version != 1 || created.Status != apitypes.FeePackageStatusActive || *created.Fees[0].Debit.BalanceKey != "default" {
		t.Fatalf("created = %+v", created)
	}

	simulation := f.simulate("50000", payer)
	if simulation.FeeVersion == nil || *simulation.FeeVersion != 1 || simulation.RouteVersion != 1 || simulation.Amount != "50000" {
		t.Fatalf("simulation = %+v", simulation)
	}
	transaction := f.pay("50000", payer)
	expectSameLegs(t, listSimulatedLegs(simulation), listEntryLegs(transaction))
	want := []feeLeg{
		{payer, apitypes.EntryKindPrincipal, "debit", "50000", "BRL", "default"},
		{f.settlement, apitypes.EntryKindPrincipal, "credit", "50000", "BRL", "default"},
		{payer, apitypes.EntryKindFee, "debit", "100", "BRL", "default"},
		{f.revenue, apitypes.EntryKindFee, "credit", "100", "BRL", "default"},
	}
	expectSameLegs(t, want, listEntryLegs(transaction))
	if entry := transaction.Entries[2]; *entry.BalanceBefore != "50000" || *entry.BalanceAfter != "49900" {
		t.Fatalf("fee entry = %+v", entry)
	}
	f.expectPosted(map[apitypes.ID]int64{payer: 49900, f.settlement: 50000, f.revenue: 100})

	var stored int
	f.queryTenant(&stored, `SELECT count(*) FROM entries WHERE transaction_id = $1 AND kind = 'fee'`, transaction.ID)
	if stored != 2 {
		t.Fatalf("stored %d fee entries in the transaction", stored)
	}
}

func TestFeeExemptionsByAccountHolderAndFreePostingsPerMonth(t *testing.T) {
	f := newFeeAPI(t)
	holder := f.createHolder(generateCPF(), apitypes.Individual, "Maria")
	exempt, free := f.openPayer("10000"), f.openPayer("10000")
	alias := "@" + ids.NewV7().String()
	held := f.createAccount(apitypes.CreateAccountRequest{LedgerID: f.ledger.ID, Alias: alias, Name: alias, HolderID: &holder.ID}).ID
	f.fund(held, "10000")
	freePerMonth := int64(2)
	f.expect(f.putFees("pix.out", apitypes.PutFeePackageRequest{
		Fees:       []apitypes.Fee{buildFee("pix", f.revenue, buildTier("0", "40", 0))},
		Exemptions: &apitypes.FeeExemptions{AccountIDs: &[]apitypes.ID{exempt}, HolderIDs: &[]apitypes.ID{holder.ID}, FreePerMonth: &freePerMonth},
	}), http.StatusCreated, nil)

	for _, payer := range []apitypes.ID{exempt, held} {
		if transaction := f.pay("100", payer); len(transaction.Entries) != 2 {
			t.Fatalf("an exempt payer paid a fee: %+v", transaction.Entries)
		}
		if used := f.readUsage(payer); used != 0 {
			t.Fatalf("an exempt payer used %d free postings", used)
		}
	}

	for i := range 2 {
		if simulation := f.simulate("100", free); len(simulation.Legs) != 2 {
			t.Fatalf("simulation %d charged a free posting", i)
		}
		if transaction := f.pay("100", free); len(transaction.Entries) != 2 {
			t.Fatalf("free posting %d charged: %+v", i, transaction.Entries)
		}
	}
	simulation := f.simulate("100", free)
	transaction := f.pay("100", free)
	expectSameLegs(t, listSimulatedLegs(simulation), listEntryLegs(transaction))
	if readFeeCredit(transaction, f.revenue) != "40" || f.readUsage(free) != 3 {
		t.Fatalf("third posting: fee %s, used %d", readFeeCredit(transaction, f.revenue), f.readUsage(free))
	}
	f.expectPosted(map[apitypes.ID]int64{exempt: 9900, held: 9900, free: 10000 - 300 - 40, f.revenue: 40})
}

func TestPrincipalPlusFeeWithoutFundsRefusesEverything(t *testing.T) {
	f := newFeeAPI(t)
	payer := f.openPayer("1000")
	freePerMonth := int64(1)
	f.expect(f.putFees("pix.out", apitypes.PutFeePackageRequest{
		Fees:       []apitypes.Fee{buildFee("pix", f.revenue, buildTier("0", "10", 0))},
		Exemptions: &apitypes.FeeExemptions{FreePerMonth: &freePerMonth},
	}), http.StatusCreated, nil)
	f.pay("100", payer)

	key := ids.NewV7().String()
	f.expectProblem(f.payByRoute(key, "pix.out", "895", payer), http.StatusUnprocessableEntity, domain.ErrInsufficientFunds)
	replay := f.payByRoute(key, "pix.out", "895", payer)
	f.expectProblem(replay, http.StatusUnprocessableEntity, domain.ErrInsufficientFunds)
	if replay.headers.Get("Idempotent-Replayed") != "true" {
		t.Fatal("the refusal was not replayed")
	}
	f.expectPosted(map[apitypes.ID]int64{payer: 900, f.settlement: 100, f.revenue: 0})
	if used := f.readUsage(payer); used != 1 {
		t.Fatalf("the refused posting counted: used %d", used)
	}
	var transactions int
	f.queryTenant(&transactions, `SELECT count(*) FROM entries WHERE account_id = $1`, payer)
	if transactions != 2 {
		t.Fatalf("payer has %d entries, want 2 (funding and the free posting)", transactions)
	}

	transaction := f.pay("890", payer)
	if readFeeCredit(transaction, f.revenue) != "10" {
		t.Fatalf("entries = %+v", transaction.Entries)
	}
	f.expectPosted(map[apitypes.ID]int64{payer: 0, f.settlement: 990, f.revenue: 10})
}

func TestFeePackagesAreVersionedDeactivatedAndPublished(t *testing.T) {
	f := newFeeAPI(t)
	payer := f.openPayer("10000")
	request := apitypes.PutFeePackageRequest{Fees: []apitypes.Fee{buildFee("pix", f.revenue, buildTier("0", "10", 0))}}
	f.expectProblem(f.send(http.MethodGet, f.feesPath("pix.out", ""), nil), http.StatusNotFound, errs.NotFound)
	f.expectProblem(f.send(http.MethodDelete, f.feesPath("pix.out", ""), nil), http.StatusNotFound, errs.NotFound)

	var first, second, latest, pinned, inactive, again apitypes.FeePackage
	f.expect(f.putFees("pix.out", request), http.StatusCreated, &first)
	request.Fees[0].Tiers[0] = buildTier("0", "20", 0)
	f.expect(f.putFees("pix.out", request), http.StatusOK, &second)
	f.expect(f.send(http.MethodGet, f.feesPath("pix.out", ""), nil), http.StatusOK, &latest)
	f.expect(f.send(http.MethodGet, f.feesPath("pix.out", "/versions/1"), nil), http.StatusOK, &pinned)
	if second.Version != 2 || latest.ID != second.ID || pinned.ID != first.ID || *pinned.Fees[0].Tiers[0].Fixed != "10" {
		t.Fatalf("second %+v, latest %+v, pinned %+v", second, latest, pinned)
	}
	f.expectProblem(f.send(http.MethodGet, f.feesPath("pix.out", "?min_version=3"), nil), http.StatusConflict, errcodes.MinVersionNotReached)
	if readFeeCredit(f.pay("100", payer), f.revenue) != "20" {
		t.Fatal("the posting did not use the latest version")
	}

	f.expect(f.send(http.MethodDelete, f.feesPath("pix.out", ""), nil), http.StatusOK, &inactive)
	f.expect(f.send(http.MethodDelete, f.feesPath("pix.out", ""), nil), http.StatusOK, &again)
	if inactive.Version != 3 || inactive.Status != apitypes.FeePackageStatusInactive || again.ID != inactive.ID {
		t.Fatalf("inactive %+v, again %+v", inactive, again)
	}
	if transaction := f.pay("100", payer); len(transaction.Entries) != 2 {
		t.Fatalf("an inactive package charged: %+v", transaction.Entries)
	}
	if simulation := f.simulate("100", payer); simulation.FeeVersion != nil || len(simulation.Legs) != 2 {
		t.Fatalf("simulation of an inactive package = %+v", simulation)
	}
	f.expect(f.putFees("pix.out", request), http.StatusOK, nil)

	want := []string{"kura.fee_package.created.v1 v1", "kura.fee_package.updated.v1 v2", "kura.fee_package.deactivated.v1 v3", "kura.fee_package.updated.v1 v4"}
	if types := f.listFeeEvents(); !slices.Equal(types, want) {
		t.Fatalf("events = %v, want %v", types, want)
	}
}

func (f *feeAPI) listFeeEvents() []string {
	f.t.Helper()
	events := f.listOutbox(f.ledger.ID.String() + "/pix.out")
	var types []string
	for _, event := range events {
		if event.topic == "kura."+"fee_package.v1" {
			types = append(types, event.eventType+" v"+strconv.FormatInt(event.version, 10))
		}
	}
	return types
}

func TestFeePackagesRefuseWhatDoesNotFitTheRoute(t *testing.T) {
	f := newFeeAPI(t)
	payer := f.openPayer("10000")
	valid := buildFee("pix", f.revenue, buildTier("0", "10", 0))
	unknownAccount := buildFee("pix", apitypes.ID(ids.NewV7()), buildTier("0", "10", 0))
	unknownAsset := valid
	unknownAsset.Asset = "ZZZ"

	f.expectProblem(f.putFees("nope", apitypes.PutFeePackageRequest{Fees: []apitypes.Fee{valid}}), http.StatusUnprocessableEntity, catalogapi.ErrUnknownRoute)
	f.expectProblem(f.putFees("pix.out", apitypes.PutFeePackageRequest{Fees: []apitypes.Fee{unknownAccount}}), http.StatusUnprocessableEntity, catalogapi.ErrUnknownAccount)
	f.expectProblem(f.putFees("pix.out", apitypes.PutFeePackageRequest{Fees: []apitypes.Fee{unknownAsset}}), http.StatusUnprocessableEntity, catalogapi.ErrUnknownAsset)
	f.expectProblem(f.send(http.MethodPut, "/kura/v1/ledgers/"+ids.NewV7().String()+"/routes/pix.out/fees", apitypes.PutFeePackageRequest{Fees: []apitypes.Fee{valid}}),
		http.StatusUnprocessableEntity, catalogapi.ErrUnknownLedger)

	f.expect(f.putFees("pix.out", apitypes.PutFeePackageRequest{Fees: []apitypes.Fee{valid}}), http.StatusCreated, nil)
	renamed := "customer"
	f.expect(f.send(http.MethodPut, f.routesPath("/pix.out"), apitypes.UpdateRouteRequest{Legs: []apitypes.RouteLeg{
		paramLeg(renamed, "debit", callAmount), fixedLeg("settlement", f.settlement, callAmount),
	}}), http.StatusOK, nil)
	code, amount := "pix.out", "100"
	accounts := apitypes.AccountsByParam{renamed: payer}
	f.expectProblem(f.postTransaction(ids.NewV7().String(), apitypes.CreateTransactionRequest{LedgerID: f.ledger.ID, RouteCode: &code, Amount: &amount, Accounts: &accounts}),
		http.StatusUnprocessableEntity, feesapi.ErrFeePackageMismatch)
	f.expectProblem(f.send(http.MethodPost, f.feesPath("pix.out", "/simulation"), apitypes.SimulateFeesRequest{Amount: amount, Accounts: &accounts}),
		http.StatusUnprocessableEntity, feesapi.ErrFeePackageMismatch)
	f.expectPosted(map[apitypes.ID]int64{payer: 10000})
}
