//go:build integration

package integration

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	ledgerrest "github.com/kumi-blocks/kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"

	ledgerpg "github.com/kumi-blocks/kura/internal/ledger/adapters/postgres"
	"github.com/kumi-blocks/kura/internal/ledger/closing"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

type dailyCloseAPI struct {
	*feeAPI
	db *postgres.DB
}

// ledgerScope closes only the ledgers of one test, so that the fake clock does not close the days of the ledgers
// other tests keep in the same tenant.
type ledgerScope struct {
	store   closing.Store
	ledgers map[ids.UUID]bool
}

func (s ledgerScope) RunInTx(ctx context.Context, fn func(ctx context.Context, tx closing.Tx) error) error {
	return s.store.RunInTx(ctx, func(ctx context.Context, tx closing.Tx) error {
		return fn(ctx, scopedTx{Tx: tx, ledgers: s.ledgers})
	})
}

type scopedTx struct {
	closing.Tx
	ledgers map[ids.UUID]bool
}

func (t scopedTx) ListLedgers(ctx context.Context) ([]closing.Ledger, error) {
	all, err := t.Tx.ListLedgers(ctx)
	if err != nil {
		return nil, err
	}
	var scoped []closing.Ledger
	for _, ledger := range all {
		if t.ledgers[ledger.ID] {
			scoped = append(scoped, ledger)
		}
	}
	return scoped, nil
}

func newDailyCloseAPI(t *testing.T) *dailyCloseAPI {
	t.Helper()
	f := newFeeAPI(t)
	pool, err := pgxpool.New(context.Background(), shared.appURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	db := postgres.NewDB(pool, postgres.WithSchemaSuffixes("ledger", "catalog", "holders"))
	logger := slog.New(slog.DiscardHandler)
	f.router = httpkit.NewRouter(logger, newAuthentication(t, sharedTenants.Resolver, logger), &bootstrap.APIServer{
		CatalogRoutes:     bootstrap.NewCatalogRoutes(db, logger),
		TransactionRoutes: bootstrap.NewTransactionRoutes(db, logger),
		HoldRoutes:        bootstrap.NewHoldRoutes(db, logger),
		ReversalRoutes:    bootstrap.NewReversalRoutes(db, logger),
		FeeRoutes:         bootstrap.NewFeeRoutes(db, logger),
	})
	return &dailyCloseAPI{feeAPI: f, db: db}
}

func (d *dailyCloseAPI) newCloser(at time.Time, ledgers ...ids.UUID) *closing.CloseDays {
	scope := ledgerScope{store: bootstrap.NewDailyCloseStore(d.db, time.Minute), ledgers: make(map[ids.UUID]bool)}
	for _, ledger := range ledgers {
		scope.ledgers[ledger] = true
	}
	return closing.NewCloseDays(scope, clock.NewFake(at), 0)
}

func (d *dailyCloseAPI) closeDays(closer *closing.CloseDays) closing.CloseDaysOutput {
	d.t.Helper()
	out, err := closer.Execute(tenancy.WithTenant(context.Background(), d.tenant))
	if err != nil {
		d.t.Fatal(err)
	}
	if len(out.Failed) != 0 {
		d.t.Fatalf("failed: %v", out.Failed)
	}
	return out
}

func (d *dailyCloseAPI) post(path, body string) catalogResponse {
	d.t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	req.Header.Set("Idempotency-Key", ids.NewV7().String())
	setToken(req, d.tenant)
	rec := httptest.NewRecorder()
	d.router.ServeHTTP(rec, req)
	return catalogResponse{status: rec.Code, body: rec.Body.Bytes(), headers: rec.Header()}
}

func (d *dailyCloseAPI) transfer(from, to ledgerrest.Id, amount string, noted bool) ledgerrest.Transaction {
	d.t.Helper()
	legs := []ledgerrest.Leg{
		{AccountId: from, Direction: "debit", Amount: amount, Asset: "BRL"},
		{AccountId: to, Direction: "credit", Amount: amount, Asset: "BRL"},
	}
	var transaction ledgerrest.Transaction
	d.expect(d.postTransaction(ids.NewV7().String(), ledgerrest.CreateTransactionRequest{LedgerId: d.ledger.Id, Legs: &legs, Noted: &noted}), http.StatusCreated, &transaction)
	return transaction
}

// runEveryKindOfMovement posts, holds, commits, cancels, reverses, charges a fee and notes, on the test's ledger.
func (d *dailyCloseAPI) runEveryKindOfMovement() {
	d.t.Helper()
	payer := d.openPayer("100000")
	payee := d.openAccount(false)
	d.expect(d.putFees("pix.out", ledgerrest.PutFeePackageRequest{Fees: []ledgerrest.Fee{buildFee("pix", d.revenue, buildTier("0", "50", 0))}}), http.StatusCreated, nil)
	d.pay("1000", payer)

	transfer := d.transfer(payer, payee, "700", false)
	d.expect(d.post("/ledger/v1/transactions/"+transfer.Id.String()+"/reversal", `{}`), http.StatusCreated, nil)
	d.transfer(payer, payee, "5", true)

	hold := `{"ledger_id":"` + d.ledger.Id.String() + `","account_id":"` + payer.String() + `","amount":"300","asset":"BRL"}`
	var committed, canceled ledgerrest.Hold
	d.expect(d.post("/ledger/v1/holds", hold), http.StatusCreated, &committed)
	d.expect(d.post("/ledger/v1/holds", hold), http.StatusCreated, &canceled)
	capture := `{"legs":[` + buildLegJSON(ids.UUID(payer), "debit", "250") + `,` + buildLegJSON(ids.UUID(payee), "credit", "250") + `]}`
	d.expect(d.post("/ledger/v1/holds/"+committed.Id.String()+"/commit", capture), http.StatusOK, nil)
	d.expect(d.post("/ledger/v1/holds/"+canceled.Id.String()+"/cancel", ""), http.StatusOK, nil)
}

type storedBalance struct {
	ref            domain.BalanceRef
	posted, onHold int64
}

func (d *dailyCloseAPI) listLedgerBalances(ledger ledgerrest.Id) map[domain.BalanceRef]storedBalance {
	d.t.Helper()
	tx := beginScoped(d.t, connect(d.t, shared.appURL), tenantSchemaA, d.tenant.ID.String())
	rows, err := tx.Query(context.Background(), `SELECT b.account_id, b.asset_code, b.balance_key, b.posted, b.on_hold
		FROM balances b JOIN accounts a ON a.id = b.account_id WHERE a.ledger_id = $1 AND b.version > 0`, ledger)
	if err != nil {
		d.t.Fatal(err)
	}
	defer rows.Close()
	balances := make(map[domain.BalanceRef]storedBalance)
	for rows.Next() {
		var b storedBalance
		if err := rows.Scan(&b.ref.AccountID, &b.ref.Asset, &b.ref.Key, &b.posted, &b.onHold); err != nil {
			d.t.Fatal(err)
		}
		balances[b.ref] = b
	}
	if err := rows.Err(); err != nil {
		d.t.Fatal(err)
	}
	return balances
}

func (d *dailyCloseAPI) countCompletedEvents(ledger ledgerrest.Id, day time.Time) int {
	d.t.Helper()
	var count int
	d.queryTenant(&count, `SELECT count(*) FROM outbox WHERE aggregate_id = $1 AND event_type = $2`,
		ledger.String()+":"+closing.FormatDay(day), ledgerpg.DailyCloseCompletedV1)
	return count
}

func expectBalanceRowsMatchTheTruth(t *testing.T, reports []closing.Report, truth map[domain.BalanceRef]storedBalance) {
	t.Helper()
	last := make(map[domain.BalanceRef]closing.BalanceClose)
	moved := make(map[domain.BalanceRef]int64)
	for _, report := range reports {
		if report.Status != closing.StatusBalanced {
			t.Fatalf("%s is %s: %+v", closing.FormatDay(report.Day), report.Status, report.Discrepancies)
		}
		for _, balance := range report.Balances {
			if previous, ok := last[balance.Ref]; ok && balance.OpeningPosted != previous.ClosingPosted {
				t.Errorf("%v opens %s at %d, closed at %d", balance.Ref, closing.FormatDay(report.Day), balance.OpeningPosted, previous.ClosingPosted)
			}
			moved[balance.Ref] += balance.ClosingPosted - balance.OpeningPosted
			last[balance.Ref] = balance
		}
	}
	if len(last) != len(truth) {
		t.Fatalf("closes moved %d balances, the ledger has %d", len(last), len(truth))
	}
	for ref, balance := range truth {
		closed := last[ref]
		if closed.ClosingPosted != balance.posted || closed.ClosingOnHold != balance.onHold || moved[ref] != balance.posted {
			t.Errorf("%v closed at posted %d on hold %d (moved %d), the truth is %d and %d", ref, closed.ClosingPosted, closed.ClosingOnHold, moved[ref], balance.posted, balance.onHold)
		}
	}
}

func TestDailyCloseClosesEveryKindOfMovementBalancedAndCatchesUpInOrder(t *testing.T) {
	d := newDailyCloseAPI(t)
	d.runEveryKindOfMovement()
	createdAt := d.ledger.CreatedAt
	first := closing.ReadDayOf(createdAt, time.UTC)
	_, thirdEnds := closing.ComputeDayBounds(closing.AddDays(first, 2), time.UTC)
	closer := d.newCloser(thirdEnds, ids.UUID(d.ledger.Id))

	out := d.closeDays(closer)
	if len(out.Closed) != 3 {
		t.Fatalf("closed %d days, want 3", len(out.Closed))
	}
	for i, report := range out.Closed {
		if want := closing.AddDays(first, i); !report.Day.Equal(want) {
			t.Fatalf("close %d is %s, want %s", i, closing.FormatDay(report.Day), closing.FormatDay(want))
		}
	}
	expectBalanceRowsMatchTheTruth(t, out.Closed, d.listLedgerBalances(d.ledger.Id))
	if out.Closed[0].TransactionsCount == 0 || len(out.Closed[0].Assets) != 1 || out.Closed[0].Assets[0].NotedDebits != 5 {
		t.Fatalf("first day: %+v", out.Closed[0])
	}
	last := out.Closed[2]
	if last.Status != closing.StatusBalanced || last.TransactionsCount != 0 || len(last.Balances) != 0 || len(last.Assets) != 0 {
		t.Fatalf("an empty day closes balanced and empty: %+v", last)
	}

	if again := d.closeDays(closer); len(again.Closed) != 0 {
		t.Fatalf("a rerun closed %d days again", len(again.Closed))
	}
	for _, report := range out.Closed {
		if n := d.countCompletedEvents(d.ledger.Id, report.Day); n != 1 {
			t.Fatalf("%s has %d completed events", closing.FormatDay(report.Day), n)
		}
	}
	d.expectClosesServed(out.Closed)
}

func (d *dailyCloseAPI) expectClosesServed(reports []closing.Report) {
	d.t.Helper()
	closes := "/ledger/v1/ledgers/" + d.ledger.Id.String() + "/closes"
	var list ledgerrest.DailyCloseList
	d.expect(d.send(http.MethodGet, closes+"?limit=2", nil), http.StatusOK, &list)
	if len(list.Data) != 2 || !list.Page.HasMore || list.Data[0].Day.String() != closing.FormatDay(reports[2].Day) {
		d.t.Fatalf("first page: %+v", list)
	}
	d.expect(d.send(http.MethodGet, closes+"?limit=2&cursor="+*list.Page.NextCursor, nil), http.StatusOK, &list)
	if len(list.Data) != 1 || list.Page.HasMore || list.Data[0].Day.String() != closing.FormatDay(reports[0].Day) {
		d.t.Fatalf("second page: %+v", list)
	}
	d.expectDayServed(closes, reports[0])
	notClosed := closes + "/" + closing.FormatDay(closing.AddDays(reports[2].Day, 1))
	d.expect(d.send(http.MethodGet, notClosed, nil), http.StatusNotFound, nil)
	d.expect(d.send(http.MethodGet, notClosed+"/balances", nil), http.StatusNotFound, nil)
}

func (d *dailyCloseAPI) expectDayServed(closes string, first closing.Report) {
	d.t.Helper()
	day := closes + "/" + closing.FormatDay(first.Day)
	var summary ledgerrest.DailyClose
	d.expect(d.send(http.MethodGet, day, nil), http.StatusOK, &summary)
	if summary.Status != ledgerrest.Balanced || summary.BalancesCount != int64(len(first.Balances)) ||
		summary.TransactionsCount != first.TransactionsCount || summary.Timezone != "UTC" {
		d.t.Fatalf("summary: %+v", summary)
	}

	var balances ledgerrest.DailyCloseBalanceList
	d.expect(d.send(http.MethodGet, day+"/balances?limit=200", nil), http.StatusOK, &balances)
	if len(balances.Data) != len(first.Balances) {
		d.t.Fatalf("served %d balances, closed %d", len(balances.Data), len(first.Balances))
	}
	for i, balance := range balances.Data {
		want := first.Balances[i]
		if ids.UUID(balance.AccountId) != want.Ref.AccountID || balance.ClosingPosted != strconv.FormatInt(want.ClosingPosted, 10) {
			d.t.Fatalf("balance %d: %+v, closed %+v", i, balance, want)
		}
	}
	payee := first.Balances[0].Ref.AccountID
	d.expect(d.send(http.MethodGet, day+"/balances?account_id="+payee.String()+"&asset=BRL", nil), http.StatusOK, &balances)
	if len(balances.Data) == 0 || ids.UUID(balances.Data[0].AccountId) != payee {
		d.t.Fatalf("filtered: %+v", balances.Data)
	}
}

func TestDailyCloseIsTakenByOneWorkerWhenTwoRunTogether(t *testing.T) {
	d := newDailyCloseAPI(t)
	d.transfer(d.funding, d.settlement, "100", false)
	first := closing.ReadDayOf(d.ledger.CreatedAt, time.UTC)
	_, ends := closing.ComputeDayBounds(closing.AddDays(first, 3), time.UTC)

	var wg sync.WaitGroup
	closed := make([]int, 2)
	for i := range closed {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := d.newCloser(ends, ids.UUID(d.ledger.Id)).Execute(tenancy.WithTenant(context.Background(), d.tenant))
			if err != nil {
				t.Error(err)
				return
			}
			closed[i] = len(out.Closed)
		}()
	}
	wg.Wait()
	if closed[0]+closed[1] != 4 {
		t.Fatalf("the workers closed %v days, want the 4 between them", closed)
	}
	for day := range 4 {
		if n := d.countCompletedEvents(d.ledger.Id, closing.AddDays(first, day)); n != 1 {
			t.Fatalf("day %d has %d completed events", day, n)
		}
	}
	var rows int
	d.queryTenant(&rows, `SELECT count(*) FROM daily_closes WHERE ledger_id = $1`, d.ledger.Id)
	if rows != 4 {
		t.Fatalf("%d closes stored, want 4", rows)
	}
	if again := d.closeDays(d.newCloser(ends, ids.UUID(d.ledger.Id))); len(again.Closed) != 0 {
		t.Fatalf("closed %d days again", len(again.Closed))
	}
}

func TestDailyCloseReportsATamperedOperation(t *testing.T) {
	d := newDailyCloseAPI(t)
	transfer := d.transfer(d.funding, d.settlement, "100", false)
	admin := connect(t, shared.adminURL)
	tag, err := admin.Exec(context.Background(), `UPDATE tenant_a_ledger.operations SET posted_after = posted_after + 1
		WHERE transaction_id = $1 AND account_id = $2`, transfer.Id, d.settlement)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("tamper: %v, %d rows", err, tag.RowsAffected())
	}

	first := closing.ReadDayOf(d.ledger.CreatedAt, time.UTC)
	_, ends := closing.ComputeDayBounds(first, time.UTC)
	out := d.closeDays(d.newCloser(ends, ids.UUID(d.ledger.Id)))
	if len(out.Closed) != 1 || out.Closed[0].Status != closing.StatusUnbalanced {
		t.Fatalf("closes: %+v", out.Closed)
	}
	discrepancies := out.Closed[0].Discrepancies
	if len(discrepancies) != 1 || discrepancies[0].Check != closing.CheckEntriesMatchOperations ||
		discrepancies[0].Ref == nil || discrepancies[0].Ref.AccountID != ids.UUID(d.settlement) || readGap(t, discrepancies[0]) != 1 {
		t.Fatalf("discrepancies: %+v", discrepancies)
	}

	var summary ledgerrest.DailyClose
	d.expect(d.send(http.MethodGet, "/ledger/v1/ledgers/"+d.ledger.Id.String()+"/closes/"+closing.FormatDay(first), nil), http.StatusOK, &summary)
	if summary.Status != ledgerrest.Unbalanced || len(summary.Discrepancies) != 1 ||
		summary.Discrepancies[0].Check != ledgerrest.EntriesMatchOperations {
		t.Fatalf("served: %+v", summary)
	}
	var stored int
	d.queryTenant(&stored, `SELECT count(*) FROM daily_close_discrepancies WHERE ledger_id = $1`, d.ledger.Id)
	if stored != 1 {
		t.Fatalf("%d discrepancies stored", stored)
	}
}

func readGap(t *testing.T, discrepancy closing.Discrepancy) int64 {
	t.Helper()
	expected, err := strconv.ParseInt(discrepancy.Expected, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	actual, err := strconv.ParseInt(discrepancy.Actual, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return actual - expected
}
