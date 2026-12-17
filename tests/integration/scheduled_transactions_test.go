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
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	ledgerrest "github.com/kumi-blocks/kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"

	"github.com/kumi-blocks/kura/internal/catalog/catalogapi"
	ledgerpg "github.com/kumi-blocks/kura/internal/ledger/adapters/postgres"
	"github.com/kumi-blocks/kura/internal/ledger/command"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

const scheduleLead = 300 * time.Millisecond

type scheduledAPI struct {
	*routeAPI
	payer, payee ledgerrest.Id
}

func newScheduledAPI(t *testing.T) *scheduledAPI {
	t.Helper()
	api := newRouteAPI(t)
	logger := slog.New(slog.DiscardHandler)
	api.router = httpkit.NewRouter(logger, newAuthentication(t, sharedTenants.Resolver, logger), &bootstrap.APIServer{
		CatalogRoutes:              bootstrap.NewCatalogRoutes(api.db, logger),
		TransactionRoutes:          bootstrap.NewTransactionRoutes(api.db, logger),
		ScheduledTransactionRoutes: bootstrap.NewScheduledTransactionRoutes(api.db, logger),
	})
	s := &scheduledAPI{routeAPI: api, payer: api.openAccount(false), payee: api.openAccount(false)}
	funding := api.openAccount(true)
	legs := []ledgerrest.Leg{
		{AccountId: funding, Direction: "debit", Amount: "1000", Asset: "BRL"},
		{AccountId: s.payer, Direction: "credit", Amount: "1000", Asset: "BRL"},
	}
	api.expect(api.postTransaction(ids.NewV7().String(), ledgerrest.CreateTransactionRequest{LedgerId: api.ledger.Id, Legs: &legs}), http.StatusCreated, nil)
	return s
}

func newScheduledPoster(t *testing.T) *command.PostDueScheduledTransactions {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), shared.appURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return command.NewPostDueScheduledTransactions(bootstrap.NewPostingStore(postgres.NewDB(pool, postgres.WithSchemaSuffixes("ledger", "catalog"))), clock.System())
}

func (s *scheduledAPI) sendWithKey(path, key string, body any) catalogResponse {
	s.t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			s.t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(http.MethodPost, path, reader)
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	setToken(req, s.tenant)
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)
	return catalogResponse{status: rec.Code, body: rec.Body.Bytes(), headers: rec.Header()}
}

func (s *scheduledAPI) buildTransfer(amount string, executeAt time.Time) ledgerrest.CreateScheduledTransactionRequest {
	legs := []ledgerrest.Leg{
		{AccountId: s.payer, Direction: "debit", Amount: amount, Asset: "BRL"},
		{AccountId: s.payee, Direction: "credit", Amount: amount, Asset: "BRL"},
	}
	return ledgerrest.CreateScheduledTransactionRequest{LedgerId: s.ledger.Id, ExecuteAt: executeAt, Legs: &legs}
}

func (s *scheduledAPI) schedule(request ledgerrest.CreateScheduledTransactionRequest) ledgerrest.ScheduledTransaction {
	s.t.Helper()
	var scheduled ledgerrest.ScheduledTransaction
	s.expect(s.sendWithKey("/ledger/v1/scheduled-transactions", ids.NewV7().String(), request), http.StatusCreated, &scheduled)
	return scheduled
}

func (s *scheduledAPI) cancel(id ledgerrest.Id) catalogResponse {
	s.t.Helper()
	return s.sendWithKey("/ledger/v1/scheduled-transactions/"+id.String()+"/cancel", "", nil)
}

func (s *scheduledAPI) runDue(poster *command.PostDueScheduledTransactions) command.PostDueScheduledTransactionsOutput {
	s.t.Helper()
	out, err := poster.Execute(tenancy.WithTenant(context.Background(), s.tenant), command.PostDueScheduledTransactionsInput{Limit: 100})
	if err != nil {
		s.t.Fatalf("post due: %v", err)
	}
	return out
}

func (s *scheduledAPI) readPosted(account ledgerrest.Id) (posted, version int64) {
	s.t.Helper()
	tx := beginScoped(s.t, connect(s.t, shared.appURL), tenantSchemaA, s.tenant.ID.String())
	defer func() { _ = tx.Rollback(context.Background()) }()
	err := tx.QueryRow(context.Background(), `SELECT posted, version FROM balances WHERE account_id = $1 AND asset_code = 'BRL' AND balance_key = 'default'`, account).
		Scan(&posted, &version)
	if err != nil {
		s.t.Fatal(err)
	}
	return posted, version
}

func (s *scheduledAPI) readState(id ledgerrest.Id) (status string, postings int) {
	s.t.Helper()
	s.queryTenant(&status, `SELECT status FROM scheduled_transactions WHERE id = $1`, id)
	s.queryTenant(&postings, `SELECT count(*) FROM transactions WHERE scheduled_transaction_id = $1`, id)
	return status, postings
}

func (s *scheduledAPI) expectEventTypes(id ledgerrest.Id, want ...string) {
	s.t.Helper()
	rows := s.listOutbox(id.String())
	got := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.topic != ledgerpg.ScheduledTransactionTopicV1 {
			s.t.Fatalf("event %s on topic %s", row.eventType, row.topic)
		}
		got = append(got, row.eventType)
	}
	if !slices.Equal(got, want) {
		s.t.Fatalf("events of %s = %v, want %v", id, got, want)
	}
}

func waitUntilDue(executeAt time.Time) {
	time.Sleep(time.Until(executeAt) + 20*time.Millisecond)
}

func TestScheduledTransactionIsPostedOnceByTwoSchedulers(t *testing.T) {
	s := newScheduledAPI(t)
	executeAt := time.Now().Add(scheduleLead)
	scheduled := make([]ledgerrest.ScheduledTransaction, 0, 6)
	for i := range 6 {
		request := s.buildTransfer("100", executeAt)
		request.ExternalId = ptr("rent-" + ids.NewV7().String())
		if i == 0 {
			request.Description = ptr("Rent")
		}
		scheduled = append(scheduled, s.schedule(request))
	}
	if posted, _ := s.readPosted(s.payer); posted != 1000 {
		t.Fatalf("scheduling moved the payer to %d", posted)
	}
	waitUntilDue(executeAt)

	seen := s.runInParallel(newScheduledPoster(t), newScheduledPoster(t))

	for _, item := range scheduled {
		if seen[ids.UUID(item.Id)] != 1 {
			t.Fatalf("scheduled transaction %s posted %d times by the two schedulers", item.Id, seen[ids.UUID(item.Id)])
		}
		s.expectPostedOnce(item.Id)
	}
	if posted, _ := s.readPosted(s.payer); posted != 400 {
		t.Fatalf("payer has %d, want 400", posted)
	}
	s.expectProjectedPosting(scheduled[0].Id, executeAt)
}

func (s *scheduledAPI) runInParallel(posters ...*command.PostDueScheduledTransactions) map[ids.UUID]int {
	s.t.Helper()
	outs := make([]command.PostDueScheduledTransactionsOutput, len(posters))
	var wg sync.WaitGroup
	for i, poster := range posters {
		wg.Go(func() { outs[i] = s.runDue(poster) })
	}
	wg.Wait()
	seen := map[ids.UUID]int{}
	for _, out := range outs {
		for _, posted := range out.Posted {
			seen[posted.ID]++
		}
	}
	return seen
}

func (s *scheduledAPI) expectPostedOnce(id ledgerrest.Id) {
	s.t.Helper()
	if status, postings := s.readState(id); status != "posted" || postings != 1 {
		s.t.Fatalf("%s is %s with %d postings, want posted once", id, status, postings)
	}
	s.expectEventTypes(id, ledgerpg.ScheduledTransactionCreatedV1, ledgerpg.ScheduledTransactionPostedV1)
}

func (s *scheduledAPI) expectProjectedPosting(id ledgerrest.Id, executeAt time.Time) {
	s.t.Helper()
	t := s.t
	var got ledgerrest.ScheduledTransaction
	s.expect(s.send(http.MethodGet, "/ledger/v1/scheduled-transactions/"+id.String()+"?min_version=2", nil), http.StatusOK, &got)
	if got.Status != ledgerrest.ScheduledTransactionStatusPosted || got.Version != 2 || got.TransactionId == nil || got.ExecutedAt == nil ||
		got.ExecutedAt.Before(executeAt) || *got.Description != "Rent" {
		t.Fatalf("projected = %+v", got)
	}
	var transaction ledgerrest.Transaction
	s.expect(s.send(http.MethodGet, "/ledger/v1/transactions/"+got.TransactionId.String(), nil), http.StatusOK, &transaction)
	if transaction.ScheduledTransactionId == nil || *transaction.ScheduledTransactionId != got.Id || *transaction.ExternalId != *got.ExternalId ||
		!transaction.CreatedAt.Equal(*got.ExecutedAt) || transaction.Type != ledgerrest.Posting {
		t.Fatalf("transaction = %+v", transaction)
	}
}

func TestScheduledTransactionFailsOnInsufficientFundsWithoutMovingMoney(t *testing.T) {
	s := newScheduledAPI(t)
	executeAt := time.Now().Add(scheduleLead)
	scheduled := s.schedule(s.buildTransfer("5000", executeAt))
	_, versionBefore := s.readPosted(s.payer)
	waitUntilDue(executeAt)

	out := s.runDue(newScheduledPoster(t))

	if !slices.ContainsFunc(out.Failed, func(f domain.ScheduledTransaction) bool { return f.ID == ids.UUID(scheduled.Id) }) {
		t.Fatalf("failed = %+v, want %s", out.Failed, scheduled.Id)
	}
	if status, postings := s.readState(scheduled.Id); status != "failed" || postings != 0 {
		t.Fatalf("status %s with %d postings, want failed and none", status, postings)
	}
	if posted, version := s.readPosted(s.payer); posted != 1000 || version != versionBefore {
		t.Fatalf("payer %d at version %d, want 1000 at %d", posted, version, versionBefore)
	}
	s.expectEventTypes(scheduled.Id, ledgerpg.ScheduledTransactionCreatedV1, ledgerpg.ScheduledTransactionFailedV1)

	var got ledgerrest.ScheduledTransaction
	s.expect(s.send(http.MethodGet, "/ledger/v1/scheduled-transactions/"+scheduled.Id.String()+"?min_version=2", nil), http.StatusOK, &got)
	if got.Status != ledgerrest.ScheduledTransactionStatusFailed || got.Failure == nil || got.Failure.Code != string(domain.ErrInsufficientFunds.Code) ||
		got.Failure.Detail == nil || got.TransactionId != nil {
		t.Fatalf("projected = %+v", got)
	}
	s.expectProblem(s.cancel(scheduled.Id), http.StatusConflict, domain.ErrScheduledTransactionNotPending)
	if again := s.runDue(newScheduledPoster(t)); slices.ContainsFunc(again.Failed, func(f domain.ScheduledTransaction) bool { return f.ID == ids.UUID(scheduled.Id) }) {
		t.Fatal("a failed scheduled transaction ran again")
	}
}

func TestCancelRetriedWithItsKeyReplaysTheFirstAnswer(t *testing.T) {
	s := newScheduledAPI(t)
	scheduled := s.schedule(s.buildTransfer("10", time.Now().Add(time.Hour)))
	path := "/ledger/v1/scheduled-transactions/" + scheduled.Id.String() + "/cancel"
	key := ids.NewV7().String()

	first := s.sendWithKey(path, key, nil)
	replay := s.sendWithKey(path, key, nil)
	if first.status != http.StatusOK || replay.status != http.StatusOK || replay.headers.Get("Idempotent-Replayed") != "true" || !bytes.Equal(replay.body, first.body) {
		t.Fatalf("first %d %s, replay %d %s", first.status, first.body, replay.status, replay.body)
	}
	s.expectProblem(s.sendWithKey(path, ids.NewV7().String(), nil), http.StatusConflict, domain.ErrScheduledTransactionNotPending)
	s.expectEventTypes(scheduled.Id, ledgerpg.ScheduledTransactionCreatedV1, ledgerpg.ScheduledTransactionCanceledV1)
}

func TestCancelRacingTheSchedulerNeverPostsACanceledTransaction(t *testing.T) {
	s := newScheduledAPI(t)
	executeAt := time.Now().Add(scheduleLead)
	scheduled := make([]ledgerrest.ScheduledTransaction, 0, 8)
	for range 8 {
		scheduled = append(scheduled, s.schedule(s.buildTransfer("10", executeAt)))
	}
	waitUntilDue(executeAt)

	poster := newScheduledPoster(t)
	cancels := make([]catalogResponse, len(scheduled))
	var wg sync.WaitGroup
	wg.Go(func() { s.runDue(poster) })
	for i, item := range scheduled {
		wg.Go(func() { cancels[i] = s.cancel(item.Id) })
	}
	wg.Wait()
	s.runDue(poster)

	canceled := 0
	for i, item := range scheduled {
		status, postings := s.readState(item.Id)
		switch cancels[i].status {
		case http.StatusOK:
			canceled++
			if status != "canceled" || postings != 0 {
				t.Fatalf("%s canceled with 200 is %s with %d postings", item.Id, status, postings)
			}
			s.expectEventTypes(item.Id, ledgerpg.ScheduledTransactionCreatedV1, ledgerpg.ScheduledTransactionCanceledV1)
		case http.StatusConflict:
			s.expectProblem(cancels[i], http.StatusConflict, domain.ErrScheduledTransactionNotPending)
			if status != "posted" || postings != 1 {
				t.Fatalf("%s refused to cancel is %s with %d postings", item.Id, status, postings)
			}
		default:
			t.Fatalf("cancel of %s: %d %s", item.Id, cancels[i].status, cancels[i].body)
		}
	}
	if posted, _ := s.readPosted(s.payer); posted != 1000-int64(10*(len(scheduled)-canceled)) {
		t.Fatalf("payer %d after %d cancels", posted, canceled)
	}
	t.Logf("%d of %d canceled before the scheduler took them", canceled, len(scheduled))

	s.expectProblem(s.cancel(ledgerrest.Id(ids.NewV7())), http.StatusNotFound, errs.NotFound)
}

func TestScheduledTransactionExternalID(t *testing.T) {
	s := newScheduledAPI(t)
	externalID := "once-" + ids.NewV7().String()
	request := s.buildTransfer("10", time.Now().Add(time.Hour))
	request.ExternalId = &externalID
	key := ids.NewV7().String()
	first := s.sendWithKey("/ledger/v1/scheduled-transactions", key, request)
	s.expect(first, http.StatusCreated, nil)
	replay := s.sendWithKey("/ledger/v1/scheduled-transactions", key, request)
	if replay.status != http.StatusCreated || replay.headers.Get("Idempotent-Replayed") != "true" {
		t.Fatalf("replay: %d %s", replay.status, replay.body)
	}
	s.expectProblem(s.sendWithKey("/ledger/v1/scheduled-transactions", ids.NewV7().String(), request), http.StatusConflict, errs.Conflict)

	taken := "taken-" + ids.NewV7().String()
	legs := []ledgerrest.Leg{
		{AccountId: s.payer, Direction: "debit", Amount: "1", Asset: "BRL"},
		{AccountId: s.payee, Direction: "credit", Amount: "1", Asset: "BRL"},
	}
	s.expect(s.postTransaction(ids.NewV7().String(), ledgerrest.CreateTransactionRequest{LedgerId: s.ledger.Id, ExternalId: &taken, Legs: &legs}), http.StatusCreated, nil)
	executeAt := time.Now().Add(scheduleLead)
	clash := s.buildTransfer("10", executeAt)
	clash.ExternalId = &taken
	scheduled := s.schedule(clash)
	waitUntilDue(executeAt)
	s.runDue(newScheduledPoster(t))

	var failureCode string
	s.queryTenant(&failureCode, `SELECT failure_code FROM scheduled_transactions WHERE id = $1`, scheduled.Id)
	if status, postings := s.readState(scheduled.Id); status != "failed" || postings != 0 || failureCode != string(errs.Conflict.Code) {
		t.Fatalf("status %s, %d postings, failure %s; want failed with KUMI-0006", status, postings, failureCode)
	}
}

func TestScheduledTransactionRefusesWhatCanBeCheckedNow(t *testing.T) {
	s := newScheduledAPI(t)
	past := s.buildTransfer("10", time.Now().Add(-time.Minute))
	problem := s.expectProblem(s.sendWithKey("/ledger/v1/scheduled-transactions", ids.NewV7().String(), past), http.StatusBadRequest, errs.ValidationFailed)
	if len(problem.Errors) != 1 || problem.Errors[0].Field != "execute_at" {
		t.Fatalf("errors = %+v", problem.Errors)
	}
	unknown := s.buildTransfer("10", time.Now().Add(time.Hour))
	(*unknown.Legs)[1].AccountId = ledgerrest.Id(ids.NewV7())
	s.expectProblem(s.sendWithKey("/ledger/v1/scheduled-transactions", ids.NewV7().String(), unknown), http.StatusUnprocessableEntity, catalogapi.ErrUnknownAccount)
	s.expect(s.updateStatus(s.payee, ledgerrest.AccountStatusBlocked), http.StatusOK, nil)
	s.expectProblem(s.sendWithKey("/ledger/v1/scheduled-transactions", ids.NewV7().String(), s.buildTransfer("10", time.Now().Add(time.Hour))),
		http.StatusUnprocessableEntity, catalogapi.ErrAccountBlocked)
	s.expectProblem(s.sendWithKey("/ledger/v1/scheduled-transactions", "", s.buildTransfer("10", time.Now().Add(time.Hour))), http.StatusBadRequest, errs.IdempotencyKeyRequired)
}

func TestScheduledRouteIsPostedWithTheRouteVersionCurrentAtExecution(t *testing.T) {
	s := newScheduledAPI(t)
	oldBank, newBank := s.openAccount(false), s.openAccount(false)
	s.expect(s.send(http.MethodPost, s.routesPath(""), ledgerrest.CreateRouteRequest{Code: "pix.out", Legs: []ledgerrest.RouteLeg{paramLeg("payer", "debit", callAmount), fixedLeg("bank", oldBank, callAmount)}}), http.StatusCreated, nil)
	executeAt := time.Now().Add(scheduleLead)
	code, amount := "pix.out", "250"
	accounts := map[string]ledgerrest.Id{"payer": s.payer}
	scheduled := s.schedule(ledgerrest.CreateScheduledTransactionRequest{
		LedgerId: s.ledger.Id, ExecuteAt: executeAt, RouteCode: &code, Amount: &amount, Accounts: &accounts,
	})
	if scheduled.RouteVersion != nil || scheduled.Legs != nil || *scheduled.Amount != "250" {
		t.Fatalf("scheduled = %+v, want the call as sent", scheduled)
	}
	s.expect(s.send(http.MethodPut, s.routesPath("/pix.out"), ledgerrest.UpdateRouteRequest{Legs: []ledgerrest.RouteLeg{paramLeg("payer", "debit", callAmount), fixedLeg("bank", newBank, callAmount)}}), http.StatusOK, nil)
	waitUntilDue(executeAt)

	s.runDue(newScheduledPoster(t))

	var got ledgerrest.ScheduledTransaction
	s.expect(s.send(http.MethodGet, "/ledger/v1/scheduled-transactions/"+scheduled.Id.String()+"?min_version=2", nil), http.StatusOK, &got)
	if got.Status != ledgerrest.ScheduledTransactionStatusPosted || got.TransactionId == nil {
		t.Fatalf("scheduled = %+v", got)
	}
	var transaction ledgerrest.Transaction
	s.expect(s.send(http.MethodGet, "/ledger/v1/transactions/"+got.TransactionId.String(), nil), http.StatusOK, &transaction)
	if transaction.RouteVersion == nil || *transaction.RouteVersion != 2 || transaction.Entries[1].AccountId != newBank {
		t.Fatalf("transaction = %+v, want route version 2 crediting the new bank", transaction)
	}
	if posted, _ := s.readPosted(newBank); posted != 250 {
		t.Fatalf("new bank has %d, want 250", posted)
	}

	var list ledgerrest.ScheduledTransactionList
	s.expect(s.send(http.MethodGet, "/ledger/v1/scheduled-transactions?status=posted&ledger_id="+s.ledger.Id.String(), nil), http.StatusOK, &list)
	if len(list.Data) != 1 || list.Data[0].Id != scheduled.Id {
		t.Fatalf("list = %+v", list)
	}
	s.expect(s.send(http.MethodGet, "/ledger/v1/scheduled-transactions?status=scheduled&ledger_id="+s.ledger.Id.String(), nil), http.StatusOK, &list)
	if len(list.Data) != 0 {
		t.Fatalf("scheduled list = %+v, want empty", list)
	}
}

func TestSchedulerWorkerPostsADueTransactionWithinOneInterval(t *testing.T) {
	const interval = 200 * time.Millisecond
	s := newScheduledAPI(t)
	worker, err := bootstrap.NewSchedulerWorker(s.db, fixedTenants{s.tenant},
		bootstrap.SchedulerOptions{Scan: time.Hour, Interval: interval, Batch: 100, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- worker.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})

	executeAt := time.Now().Add(500 * time.Millisecond)
	scheduled := s.schedule(s.buildTransfer("100", executeAt))
	for {
		status, _ := s.readState(scheduled.Id)
		if status != "scheduled" {
			break
		}
		if time.Since(executeAt) > 2*interval+time.Second {
			t.Fatalf("still scheduled %s after execute_at", time.Since(executeAt))
		}
		time.Sleep(20 * time.Millisecond)
	}
	if status, postings := s.readState(scheduled.Id); status != "posted" || postings != 1 {
		t.Fatalf("status %s with %d postings, want posted once", status, postings)
	}
}
