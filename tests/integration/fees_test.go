//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	ledgerrest "github.com/kumi-blocks/kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"

	"github.com/kumi-blocks/kura/internal/catalog/catalogapi"
	"github.com/kumi-blocks/kura/internal/fees/feesapi"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

type feeAPI struct {
	*routeAPI
	settlement, revenue, funding ledgerrest.Id
}

type feeLeg struct {
	account   ledgerrest.Id
	kind      ledgerrest.EntryKind
	direction ledgerrest.Direction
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
	db := postgres.NewDB(pool, postgres.WithSchemaSuffixes("ledger", "catalog", "holders"))
	logger := slog.New(slog.DiscardHandler)
	api.router = httpkit.NewRouter(logger, newAuthentication(t, sharedTenants.Resolver, logger), &bootstrap.APIServer{
		CatalogRoutes:     bootstrap.NewCatalogRoutes(db, logger),
		HolderRoutes:      bootstrap.NewHolderRoutes(db, logger),
		TransactionRoutes: bootstrap.NewTransactionRoutes(db, logger),
		HoldRoutes:        bootstrap.NewHoldRoutes(db, logger),
		FeeRoutes:         bootstrap.NewFeeRoutes(db, logger),
	})
	f := &feeAPI{routeAPI: api, settlement: api.openAccount(false), revenue: api.openAccount(false), funding: api.openAccount(true)}
	f.expect(f.send(http.MethodPost, f.routesPath(""), ledgerrest.CreateRouteRequest{Code: "pix.out", Legs: []ledgerrest.RouteLeg{
		paramLeg("payer", "debit", callAmount), fixedLeg("settlement", f.settlement, callAmount),
	}}), http.StatusCreated, nil)
	return f
}

func (f *feeAPI) fund(account ledgerrest.Id, amount string) {
	f.t.Helper()
	legs := []ledgerrest.Leg{
		{AccountId: f.funding, Direction: "debit", Amount: amount, Asset: "BRL"},
		{AccountId: account, Direction: "credit", Amount: amount, Asset: "BRL"},
	}
	f.expect(f.postTransaction(ids.NewV7().String(), ledgerrest.CreateTransactionRequest{LedgerId: f.ledger.Id, Legs: &legs}), http.StatusCreated, nil)
}

func (f *feeAPI) openPayer(amount string) ledgerrest.Id {
	f.t.Helper()
	payer := f.openAccount(false)
	f.fund(payer, amount)
	return payer
}

func (f *feeAPI) feesPath(code, suffix string) string {
	return f.routesPath("/" + code + "/fees" + suffix)
}

func (f *feeAPI) putFees(code string, request ledgerrest.PutFeePackageRequest) catalogResponse {
	f.t.Helper()
	return f.send(http.MethodPut, f.feesPath(code, ""), request)
}

func (f *feeAPI) simulate(amount string, payer ledgerrest.Id) ledgerrest.FeeSimulation {
	f.t.Helper()
	var simulation ledgerrest.FeeSimulation
	accounts := map[string]ledgerrest.Id{"payer": payer}
	f.expect(f.send(http.MethodPost, f.feesPath("pix.out", "/simulation"), ledgerrest.SimulateFeesRequest{Amount: amount, Accounts: &accounts}), http.StatusOK, &simulation)
	return simulation
}

func (f *feeAPI) payByRoute(key, code, amount string, payer ledgerrest.Id) catalogResponse {
	f.t.Helper()
	accounts := map[string]ledgerrest.Id{"payer": payer}
	return f.postTransaction(key, ledgerrest.CreateTransactionRequest{LedgerId: f.ledger.Id, RouteCode: &code, Amount: &amount, Accounts: &accounts})
}

func (f *feeAPI) pay(amount string, payer ledgerrest.Id) ledgerrest.Transaction {
	f.t.Helper()
	var transaction ledgerrest.Transaction
	f.expect(f.payByRoute(ids.NewV7().String(), "pix.out", amount, payer), http.StatusCreated, &transaction)
	return transaction
}

func (f *feeAPI) sendWithKey(path string, body any) catalogResponse {
	f.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		f.t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.Header.Set("Idempotency-Key", ids.NewV7().String())
	setToken(req, f.tenant)
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	return catalogResponse{status: rec.Code, body: rec.Body.Bytes(), headers: rec.Header()}
}

func (f *feeAPI) readPosted(account ledgerrest.Id) int64 {
	f.t.Helper()
	var posted int64
	f.queryTenant(&posted, `SELECT COALESCE(sum(posted), 0) FROM balances WHERE account_id = $1 AND asset_code = 'BRL'`, account)
	return posted
}

func (f *feeAPI) expectPosted(want map[ledgerrest.Id]int64) {
	f.t.Helper()
	for account, posted := range want {
		if got := f.readPosted(account); got != posted {
			f.t.Fatalf("account %s has %d posted, want %d", account, got, posted)
		}
	}
}

func (f *feeAPI) readUsage(payer ledgerrest.Id) int64 {
	f.t.Helper()
	var used int64
	f.queryTenant(&used, `SELECT COALESCE(sum(used), 0) FROM fee_usage WHERE ledger_id = $1 AND account_id = $2`, f.ledger.Id, payer)
	return used
}

func buildFee(name string, credit ledgerrest.Id, tiers ...ledgerrest.FeeTier) ledgerrest.Fee {
	payer := "payer"
	return ledgerrest.Fee{Name: name, Asset: "BRL", Debit: ledgerrest.FeeAccount{AccountParam: &payer}, Credit: ledgerrest.FeeAccount{AccountId: &credit}, Tiers: tiers}
}

func buildTier(from, fixed string, basisPoints int32) ledgerrest.FeeTier {
	return ledgerrest.FeeTier{FromAmount: from, Fixed: &fixed, BasisPoints: &basisPoints}
}

func listEntryLegs(transaction ledgerrest.Transaction) []feeLeg {
	legs := make([]feeLeg, 0, len(transaction.Entries))
	for _, e := range transaction.Entries {
		legs = append(legs, feeLeg{e.AccountId, e.Kind, e.Direction, e.Amount, e.Asset, e.BalanceKey})
	}
	return legs
}

func listSimulatedLegs(simulation ledgerrest.FeeSimulation) []feeLeg {
	legs := make([]feeLeg, 0, len(simulation.Legs))
	for _, l := range simulation.Legs {
		legs = append(legs, feeLeg{l.AccountId, l.Kind, l.Direction, l.Amount, l.Asset, l.BalanceKey})
	}
	return legs
}

func readFeeCredit(transaction ledgerrest.Transaction, account ledgerrest.Id) string {
	for _, e := range transaction.Entries {
		if e.Kind == ledgerrest.EntryKindFee && e.Direction == "credit" && e.AccountId == account {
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
	var created ledgerrest.FeePackage
	f.expect(f.putFees("pix.out", ledgerrest.PutFeePackageRequest{Fees: []ledgerrest.Fee{pixFee}}), http.StatusCreated, &created)
	if created.Version != 1 || created.Status != ledgerrest.FeePackageStatusActive || *created.Fees[0].Debit.BalanceKey != "default" {
		t.Fatalf("created = %+v", created)
	}

	simulation := f.simulate("50000", payer)
	if simulation.FeeVersion == nil || *simulation.FeeVersion != 1 || simulation.RouteVersion != 1 || simulation.Amount != "50000" {
		t.Fatalf("simulation = %+v", simulation)
	}
	transaction := f.pay("50000", payer)
	expectSameLegs(t, listSimulatedLegs(simulation), listEntryLegs(transaction))
	want := []feeLeg{
		{payer, ledgerrest.EntryKindPrincipal, "debit", "50000", "BRL", "default"},
		{f.settlement, ledgerrest.EntryKindPrincipal, "credit", "50000", "BRL", "default"},
		{payer, ledgerrest.EntryKindFee, "debit", "100", "BRL", "default"},
		{f.revenue, ledgerrest.EntryKindFee, "credit", "100", "BRL", "default"},
	}
	expectSameLegs(t, want, listEntryLegs(transaction))
	if entry := transaction.Entries[2]; *entry.BalanceBefore != "50000" || *entry.BalanceAfter != "49900" {
		t.Fatalf("fee entry = %+v", entry)
	}
	f.expectPosted(map[ledgerrest.Id]int64{payer: 49900, f.settlement: 50000, f.revenue: 100})

	var stored int
	f.queryTenant(&stored, `SELECT count(*) FROM entries WHERE transaction_id = $1 AND kind = 'fee'`, transaction.Id)
	if stored != 2 {
		t.Fatalf("stored %d fee entries in the transaction", stored)
	}
}

func TestFeeTiersClampsAndRoundingMatchTheSimulation(t *testing.T) {
	f := newFeeAPI(t)
	payer := f.openPayer("10000000")
	roundingRevenue := f.openAccount(false)
	tiered := buildFee("tiered", f.revenue, buildTier("0", "50", 0), buildTier("1000", "0", 150), buildTier("100000", "10", 100))
	tiered.Minimum, tiered.Maximum = ptr("20"), ptr("1500")
	rounded := buildFee("rounded", roundingRevenue, buildTier("0", "0", 50))
	f.expect(f.putFees("pix.out", ledgerrest.PutFeePackageRequest{Fees: []ledgerrest.Fee{tiered, rounded}}), http.StatusCreated, nil)

	cases := []struct {
		amount, tiered, rounded string
	}{
		{"999", "50", "5"},
		{"1000", "20", "5"},
		{"1099", "20", "5"},
		{"1100", "20", "6"},
		{"1300", "20", "7"},
		{"99999", "1500", "500"},
		{"100000", "1010", "500"},
		{"200000", "1500", "1000"},
	}
	for _, tc := range cases {
		simulation := f.simulate(tc.amount, payer)
		transaction := f.pay(tc.amount, payer)
		expectSameLegs(t, listSimulatedLegs(simulation), listEntryLegs(transaction))
		if got := readFeeCredit(transaction, f.revenue); got != tc.tiered {
			t.Errorf("amount %s: tiered fee = %s, want %s", tc.amount, got, tc.tiered)
		}
		if got := readFeeCredit(transaction, roundingRevenue); got != tc.rounded {
			t.Errorf("amount %s: rounded fee = %s, want %s", tc.amount, got, tc.rounded)
		}
	}
}

func TestFeeExemptionsByAccountHolderAndFreePostingsPerMonth(t *testing.T) {
	f := newFeeAPI(t)
	holder := f.createHolder(generateCPF(), ledgerrest.Individual, "Maria")
	exempt, free := f.openPayer("10000"), f.openPayer("10000")
	alias := "@" + ids.NewV7().String()
	held := f.createAccount(ledgerrest.CreateAccountRequest{LedgerId: f.ledger.Id, Alias: alias, Name: alias, HolderId: &holder.Id}).Id
	f.fund(held, "10000")
	freePerMonth := int64(2)
	f.expect(f.putFees("pix.out", ledgerrest.PutFeePackageRequest{
		Fees:       []ledgerrest.Fee{buildFee("pix", f.revenue, buildTier("0", "40", 0))},
		Exemptions: &ledgerrest.FeeExemptions{AccountIds: &[]ledgerrest.Id{exempt}, HolderIds: &[]ledgerrest.Id{holder.Id}, FreePerMonth: &freePerMonth},
	}), http.StatusCreated, nil)

	for _, payer := range []ledgerrest.Id{exempt, held} {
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
	f.expectPosted(map[ledgerrest.Id]int64{exempt: 9900, held: 9900, free: 10000 - 300 - 40, f.revenue: 40})
}

func TestPrincipalPlusFeeWithoutFundsRefusesEverything(t *testing.T) {
	f := newFeeAPI(t)
	payer := f.openPayer("1000")
	freePerMonth := int64(1)
	f.expect(f.putFees("pix.out", ledgerrest.PutFeePackageRequest{
		Fees:       []ledgerrest.Fee{buildFee("pix", f.revenue, buildTier("0", "10", 0))},
		Exemptions: &ledgerrest.FeeExemptions{FreePerMonth: &freePerMonth},
	}), http.StatusCreated, nil)
	f.pay("100", payer)

	key := ids.NewV7().String()
	f.expectProblem(f.payByRoute(key, "pix.out", "895", payer), http.StatusUnprocessableEntity, domain.ErrInsufficientFunds)
	replay := f.payByRoute(key, "pix.out", "895", payer)
	f.expectProblem(replay, http.StatusUnprocessableEntity, domain.ErrInsufficientFunds)
	if replay.headers.Get("Idempotent-Replayed") != "true" {
		t.Fatal("the refusal was not replayed")
	}
	f.expectPosted(map[ledgerrest.Id]int64{payer: 900, f.settlement: 100, f.revenue: 0})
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
	f.expectPosted(map[ledgerrest.Id]int64{payer: 0, f.settlement: 990, f.revenue: 10})
}

func TestFeeOnHoldCommitByRoute(t *testing.T) {
	f := newFeeAPI(t)
	payer := f.openPayer("1000")
	f.expect(f.putFees("pix.out", ledgerrest.PutFeePackageRequest{Fees: []ledgerrest.Fee{buildFee("pix", f.revenue, buildTier("0", "0", 1000))}}), http.StatusCreated, nil)

	var hold ledgerrest.Hold
	f.expect(f.sendWithKey("/ledger/v1/holds", ledgerrest.CreateHoldRequest{LedgerId: f.ledger.Id, AccountId: payer, Amount: "300", Asset: "BRL"}), http.StatusCreated, &hold)
	code, amount := "pix.out", "300"
	var result ledgerrest.CommitHoldResult
	f.expect(f.sendWithKey("/ledger/v1/holds/"+hold.Id.String()+"/commit", ledgerrest.CommitHoldRequest{RouteCode: &code, Amount: &amount}), http.StatusOK, &result)
	if result.Hold.CommittedAmount != "300" || readFeeCredit(result.Transaction, f.revenue) != "30" || len(result.Transaction.Entries) != 4 {
		t.Fatalf("result = %+v", result)
	}
	f.expectPosted(map[ledgerrest.Id]int64{payer: 670, f.settlement: 300, f.revenue: 30})

	var second ledgerrest.Hold
	f.expect(f.sendWithKey("/ledger/v1/holds", ledgerrest.CreateHoldRequest{LedgerId: f.ledger.Id, AccountId: payer, Amount: "670", Asset: "BRL"}), http.StatusCreated, &second)
	amount = "670"
	f.expectProblem(f.sendWithKey("/ledger/v1/holds/"+second.Id.String()+"/commit", ledgerrest.CommitHoldRequest{RouteCode: &code, Amount: &amount}),
		http.StatusUnprocessableEntity, domain.ErrInsufficientFunds)
	var pending ledgerrest.Hold
	f.queryTenant(&pending.Status, `SELECT status FROM holds WHERE id = $1`, second.Id)
	if pending.Status != ledgerrest.HoldStatusPending {
		t.Fatalf("hold is %s after the refused commit", pending.Status)
	}
	f.expectPosted(map[ledgerrest.Id]int64{payer: 670, f.revenue: 30})
}

func TestFeePackagesAreVersionedDeactivatedAndPublished(t *testing.T) {
	f := newFeeAPI(t)
	payer := f.openPayer("10000")
	request := ledgerrest.PutFeePackageRequest{Fees: []ledgerrest.Fee{buildFee("pix", f.revenue, buildTier("0", "10", 0))}}
	f.expectProblem(f.send(http.MethodGet, f.feesPath("pix.out", ""), nil), http.StatusNotFound, errs.NotFound)
	f.expectProblem(f.send(http.MethodDelete, f.feesPath("pix.out", ""), nil), http.StatusNotFound, errs.NotFound)

	var first, second, latest, pinned, inactive, again ledgerrest.FeePackage
	f.expect(f.putFees("pix.out", request), http.StatusCreated, &first)
	request.Fees[0].Tiers[0] = buildTier("0", "20", 0)
	f.expect(f.putFees("pix.out", request), http.StatusOK, &second)
	f.expect(f.send(http.MethodGet, f.feesPath("pix.out", ""), nil), http.StatusOK, &latest)
	f.expect(f.send(http.MethodGet, f.feesPath("pix.out", "/versions/1"), nil), http.StatusOK, &pinned)
	if second.Version != 2 || latest.Id != second.Id || pinned.Id != first.Id || *pinned.Fees[0].Tiers[0].Fixed != "10" {
		t.Fatalf("second %+v, latest %+v, pinned %+v", second, latest, pinned)
	}
	f.expectProblem(f.send(http.MethodGet, f.feesPath("pix.out", "?min_version=3"), nil), http.StatusConflict, errs.Conflict)
	if readFeeCredit(f.pay("100", payer), f.revenue) != "20" {
		t.Fatal("the posting did not use the latest version")
	}

	f.expect(f.send(http.MethodDelete, f.feesPath("pix.out", ""), nil), http.StatusOK, &inactive)
	f.expect(f.send(http.MethodDelete, f.feesPath("pix.out", ""), nil), http.StatusOK, &again)
	if inactive.Version != 3 || inactive.Status != ledgerrest.FeePackageStatusInactive || again.Id != inactive.Id {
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
	events := f.listOutbox(f.ledger.Id.String() + "/pix.out")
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
	receiver := "receiver"
	valid := buildFee("pix", f.revenue, buildTier("0", "10", 0))
	unknownParam := valid
	unknownParam.Credit = ledgerrest.FeeAccount{AccountParam: &receiver}
	unknownAccount := buildFee("pix", ledgerrest.Id(ids.NewV7()), buildTier("0", "10", 0))
	unknownAsset := valid
	unknownAsset.Asset = "ZZZ"
	badTiers := buildFee("pix", f.revenue, buildTier("5", "10", 0))
	badClamp := valid
	badClamp.Minimum, badClamp.Maximum = ptr("50"), ptr("40")

	f.expectProblem(f.putFees("nope", ledgerrest.PutFeePackageRequest{Fees: []ledgerrest.Fee{valid}}), http.StatusUnprocessableEntity, catalogapi.ErrUnknownRoute)
	f.expectProblem(f.putFees("pix.out", ledgerrest.PutFeePackageRequest{Fees: []ledgerrest.Fee{unknownParam}}), http.StatusUnprocessableEntity, feesapi.ErrFeePackageMismatch)
	f.expectProblem(f.putFees("pix.out", ledgerrest.PutFeePackageRequest{Fees: []ledgerrest.Fee{unknownAccount}}), http.StatusUnprocessableEntity, catalogapi.ErrUnknownAccount)
	f.expectProblem(f.putFees("pix.out", ledgerrest.PutFeePackageRequest{Fees: []ledgerrest.Fee{unknownAsset}}), http.StatusUnprocessableEntity, catalogapi.ErrUnknownAsset)
	f.expectProblem(f.putFees("pix.out", ledgerrest.PutFeePackageRequest{Fees: []ledgerrest.Fee{badTiers}}), http.StatusBadRequest, errs.ValidationFailed)
	f.expectProblem(f.putFees("pix.out", ledgerrest.PutFeePackageRequest{Fees: []ledgerrest.Fee{badClamp}}), http.StatusBadRequest, errs.ValidationFailed)
	f.expectProblem(f.send(http.MethodPut, "/ledger/v1/ledgers/"+ids.NewV7().String()+"/routes/pix.out/fees", ledgerrest.PutFeePackageRequest{Fees: []ledgerrest.Fee{valid}}),
		http.StatusUnprocessableEntity, catalogapi.ErrUnknownLedger)

	f.expect(f.putFees("pix.out", ledgerrest.PutFeePackageRequest{Fees: []ledgerrest.Fee{valid}}), http.StatusCreated, nil)
	renamed := "customer"
	f.expect(f.send(http.MethodPut, f.routesPath("/pix.out"), ledgerrest.UpdateRouteRequest{Legs: []ledgerrest.RouteLeg{
		paramLeg(renamed, "debit", callAmount), fixedLeg("settlement", f.settlement, callAmount),
	}}), http.StatusOK, nil)
	code, amount := "pix.out", "100"
	accounts := map[string]ledgerrest.Id{renamed: payer}
	f.expectProblem(f.postTransaction(ids.NewV7().String(), ledgerrest.CreateTransactionRequest{LedgerId: f.ledger.Id, RouteCode: &code, Amount: &amount, Accounts: &accounts}),
		http.StatusUnprocessableEntity, feesapi.ErrFeePackageMismatch)
	f.expectProblem(f.send(http.MethodPost, f.feesPath("pix.out", "/simulation"), ledgerrest.SimulateFeesRequest{Amount: amount, Accounts: &accounts}),
		http.StatusUnprocessableEntity, feesapi.ErrFeePackageMismatch)
	f.expectPosted(map[ledgerrest.Id]int64{payer: 10000})
}
