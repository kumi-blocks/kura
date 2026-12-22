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

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/kura/internal/errcodes"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/registry"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"

	ledgerpg "github.com/kumi-blocks/kura/internal/ledger/adapters/postgres"
	"github.com/kumi-blocks/kura/internal/ledger/command"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
)

const scheduleLead = 300 * time.Millisecond

type scheduledAPI struct {
	*routeAPI
	payer, payee apitypes.ID
}

func newScheduledAPI(t *testing.T) *scheduledAPI {
	t.Helper()
	api := newRouteAPI(t)
	logger := slog.New(slog.DiscardHandler)
	api.router = newRouter(t, sharedGate,
		bootstrap.NewCatalogRoutes(api.db, activeLicense{}, logger),
		bootstrap.NewTransactionRoutes(api.db, logger),
		bootstrap.NewScheduledTransactionRoutes(api.db, logger),
	)
	s := &scheduledAPI{routeAPI: api, payer: api.openAccount(false), payee: api.openAccount(false)}
	funding := api.openAccount(true)
	legs := []apitypes.Leg{
		{AccountID: funding, Direction: "debit", Amount: "1000", Asset: "BRL"},
		{AccountID: s.payer, Direction: "credit", Amount: "1000", Asset: "BRL"},
	}
	api.expect(api.postTransaction(ids.NewV7().String(), apitypes.CreateTransactionRequest{LedgerID: api.ledger.ID, Legs: &legs}), http.StatusCreated, nil)
	return s
}

func newScheduledPoster(t *testing.T) *command.PostDueScheduledTransactions {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), shared.appURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	store := bootstrap.NewPostingStore(postgres.NewDB(pool, postgres.WithSchema(productSchema, "ledger", "catalog")))
	return command.NewPostDueScheduledTransactions(store, newSharedAdmission(t), clock.System())
}

func newSharedAdmission(t *testing.T) *bootstrap.PostingAdmission {
	t.Helper()
	admission, err := bootstrap.NewPostingAdmission(sharedTenants.Registry, func(context.Context) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	return admission
}

func setTenantStatus(t *testing.T, tenant tenancy.Tenant, status tenancy.Status) {
	t.Helper()
	if err := sharedTenants.ChangeRecord(tenant.ID, func(rec *registry.Record) { rec.Status = status }); err != nil {
		t.Fatal(err)
	}
}

// suspendTenant suspends a tenant the other tests share, so the test gives it back active.
func suspendTenant(t *testing.T, tenant tenancy.Tenant) {
	t.Helper()
	t.Cleanup(func() { setTenantStatus(t, tenant, tenancy.StatusActive) })
	setTenantStatus(t, tenant, tenancy.StatusSuspended)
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

func (s *scheduledAPI) buildTransfer(amount string, executeAt time.Time) apitypes.CreateScheduledTransactionRequest {
	legs := []apitypes.Leg{
		{AccountID: s.payer, Direction: "debit", Amount: amount, Asset: "BRL"},
		{AccountID: s.payee, Direction: "credit", Amount: amount, Asset: "BRL"},
	}
	return apitypes.CreateScheduledTransactionRequest{LedgerID: s.ledger.ID, ExecuteAt: executeAt, Legs: &legs}
}

func (s *scheduledAPI) schedule(request apitypes.CreateScheduledTransactionRequest) apitypes.ScheduledTransaction {
	s.t.Helper()
	var scheduled apitypes.ScheduledTransaction
	s.expect(s.sendWithKey("/kura/v1/scheduled-transactions", ids.NewV7().String(), request), http.StatusCreated, &scheduled)
	return scheduled
}

func (s *scheduledAPI) cancel(id apitypes.ID) catalogResponse {
	s.t.Helper()
	return s.sendWithKey("/kura/v1/scheduled-transactions/"+id.String()+"/cancel", "", nil)
}

func (s *scheduledAPI) runDue(poster *command.PostDueScheduledTransactions) command.PostDueScheduledTransactionsOutput {
	s.t.Helper()
	out, err := poster.Execute(tenancy.WithTenant(context.Background(), s.tenant), command.PostDueScheduledTransactionsInput{Limit: 100})
	if err != nil {
		s.t.Fatalf("post due: %v", err)
	}
	return out
}

func (s *scheduledAPI) readPosted(account apitypes.ID) (posted, version int64) {
	s.t.Helper()
	conn := connect(s.t, shared.appURL)
	defer func() { _ = conn.Close(context.Background()) }()
	err := beginScoped(s.t, conn, productSchema, s.tenant.ID.String()).QueryRow(context.Background(), `SELECT posted, version FROM balances WHERE account_id = $1 AND asset_code = 'BRL' AND balance_key = 'default'`, account).
		Scan(&posted, &version)
	if err != nil {
		s.t.Fatal(err)
	}
	return posted, version
}

func (s *scheduledAPI) readState(id apitypes.ID) (status string, postings int) {
	s.t.Helper()
	s.queryTenant(&status, `SELECT status FROM scheduled_transactions WHERE id = $1`, id)
	s.queryTenant(&postings, `SELECT count(*) FROM transactions WHERE scheduled_transaction_id = $1`, id)
	return status, postings
}

func (s *scheduledAPI) expectEventTypes(id apitypes.ID, want ...string) {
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
	scheduled := make([]apitypes.ScheduledTransaction, 0, 6)
	for i := range 6 {
		request := s.buildTransfer("100", executeAt)
		request.ExternalID = ptr("rent-" + ids.NewV7().String())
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
		if seen[ids.UUID(item.ID)] != 1 {
			t.Fatalf("scheduled transaction %s posted %d times by the two schedulers", item.ID, seen[ids.UUID(item.ID)])
		}
		s.expectPostedOnce(item.ID)
	}
	if posted, _ := s.readPosted(s.payer); posted != 400 {
		t.Fatalf("payer has %d, want 400", posted)
	}
	s.expectProjectedPosting(scheduled[0].ID, executeAt)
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

func (s *scheduledAPI) expectPostedOnce(id apitypes.ID) {
	s.t.Helper()
	if status, postings := s.readState(id); status != "posted" || postings != 1 {
		s.t.Fatalf("%s is %s with %d postings, want posted once", id, status, postings)
	}
	s.expectEventTypes(id, ledgerpg.ScheduledTransactionCreatedV1, ledgerpg.ScheduledTransactionPostedV1)
}

func (s *scheduledAPI) expectProjectedPosting(id apitypes.ID, executeAt time.Time) {
	s.t.Helper()
	t := s.t
	var got apitypes.ScheduledTransaction
	s.expect(s.send(http.MethodGet, "/kura/v1/scheduled-transactions/"+id.String()+"?min_version=2", nil), http.StatusOK, &got)
	if got.Status != apitypes.ScheduledTransactionStatusPosted || got.Version != 2 || got.TransactionID == nil || got.ExecutedAt == nil ||
		got.ExecutedAt.Before(executeAt) || *got.Description != "Rent" {
		t.Fatalf("projected = %+v", got)
	}
	var transaction apitypes.Transaction
	s.expect(s.send(http.MethodGet, "/kura/v1/transactions/"+got.TransactionID.String(), nil), http.StatusOK, &transaction)
	if transaction.ScheduledTransactionID == nil || *transaction.ScheduledTransactionID != got.ID || *transaction.ExternalID != *got.ExternalID ||
		!transaction.CreatedAt.Equal(*got.ExecutedAt) || transaction.Type != apitypes.Posting {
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

	if !slices.ContainsFunc(out.Failed, func(f domain.ScheduledTransaction) bool { return f.ID == ids.UUID(scheduled.ID) }) {
		t.Fatalf("failed = %+v, want %s", out.Failed, scheduled.ID)
	}
	if status, postings := s.readState(scheduled.ID); status != "failed" || postings != 0 {
		t.Fatalf("status %s with %d postings, want failed and none", status, postings)
	}
	if posted, version := s.readPosted(s.payer); posted != 1000 || version != versionBefore {
		t.Fatalf("payer %d at version %d, want 1000 at %d", posted, version, versionBefore)
	}
	s.expectEventTypes(scheduled.ID, ledgerpg.ScheduledTransactionCreatedV1, ledgerpg.ScheduledTransactionFailedV1)

	var got apitypes.ScheduledTransaction
	s.expect(s.send(http.MethodGet, "/kura/v1/scheduled-transactions/"+scheduled.ID.String()+"?min_version=2", nil), http.StatusOK, &got)
	if got.Status != apitypes.ScheduledTransactionStatusFailed || got.Failure == nil || got.Failure.Code != string(domain.ErrInsufficientFunds.Code) ||
		got.Failure.Detail == nil || got.TransactionID != nil {
		t.Fatalf("projected = %+v", got)
	}
	s.expectProblem(s.cancel(scheduled.ID), http.StatusConflict, domain.ErrScheduledTransactionNotPending)
	if again := s.runDue(newScheduledPoster(t)); slices.ContainsFunc(again.Failed, func(f domain.ScheduledTransaction) bool { return f.ID == ids.UUID(scheduled.ID) }) {
		t.Fatal("a failed scheduled transaction ran again")
	}
}

func TestCancelRetriedWithItsKeyReplaysTheFirstAnswer(t *testing.T) {
	s := newScheduledAPI(t)
	scheduled := s.schedule(s.buildTransfer("10", time.Now().Add(time.Hour)))
	path := "/kura/v1/scheduled-transactions/" + scheduled.ID.String() + "/cancel"
	key := ids.NewV7().String()

	first := s.sendWithKey(path, key, nil)
	replay := s.sendWithKey(path, key, nil)
	if first.status != http.StatusOK || replay.status != http.StatusOK || replay.headers.Get("Idempotent-Replayed") != "true" || !bytes.Equal(replay.body, first.body) {
		t.Fatalf("first %d %s, replay %d %s", first.status, first.body, replay.status, replay.body)
	}
	s.expectProblem(s.sendWithKey(path, ids.NewV7().String(), nil), http.StatusConflict, domain.ErrScheduledTransactionNotPending)
	s.expectEventTypes(scheduled.ID, ledgerpg.ScheduledTransactionCreatedV1, ledgerpg.ScheduledTransactionCanceledV1)
}

func TestCancelRacingTheSchedulerNeverPostsACanceledTransaction(t *testing.T) {
	s := newScheduledAPI(t)
	executeAt := time.Now().Add(scheduleLead)
	scheduled := make([]apitypes.ScheduledTransaction, 0, 8)
	for range 8 {
		scheduled = append(scheduled, s.schedule(s.buildTransfer("10", executeAt)))
	}
	waitUntilDue(executeAt)

	poster := newScheduledPoster(t)
	cancels := make([]catalogResponse, len(scheduled))
	var wg sync.WaitGroup
	wg.Go(func() { s.runDue(poster) })
	for i, item := range scheduled {
		wg.Go(func() { cancels[i] = s.cancel(item.ID) })
	}
	wg.Wait()
	s.runDue(poster)

	canceled := 0
	for i, item := range scheduled {
		status, postings := s.readState(item.ID)
		switch cancels[i].status {
		case http.StatusOK:
			canceled++
			if status != "canceled" || postings != 0 {
				t.Fatalf("%s canceled with 200 is %s with %d postings", item.ID, status, postings)
			}
			s.expectEventTypes(item.ID, ledgerpg.ScheduledTransactionCreatedV1, ledgerpg.ScheduledTransactionCanceledV1)
		case http.StatusConflict:
			s.expectProblem(cancels[i], http.StatusConflict, domain.ErrScheduledTransactionNotPending)
			if status != "posted" || postings != 1 {
				t.Fatalf("%s refused to cancel is %s with %d postings", item.ID, status, postings)
			}
		default:
			t.Fatalf("cancel of %s: %d %s", item.ID, cancels[i].status, cancels[i].body)
		}
	}
	if posted, _ := s.readPosted(s.payer); posted != 1000-int64(10*(len(scheduled)-canceled)) {
		t.Fatalf("payer %d after %d cancels", posted, canceled)
	}
	t.Logf("%d of %d canceled before the scheduler took them", canceled, len(scheduled))

	s.expectProblem(s.cancel(apitypes.ID(ids.NewV7())), http.StatusNotFound, errs.NotFound)
}

func TestScheduledTransactionExternalID(t *testing.T) {
	s := newScheduledAPI(t)
	externalID := "once-" + ids.NewV7().String()
	request := s.buildTransfer("10", time.Now().Add(time.Hour))
	request.ExternalID = &externalID
	key := ids.NewV7().String()
	first := s.sendWithKey("/kura/v1/scheduled-transactions", key, request)
	s.expect(first, http.StatusCreated, nil)
	replay := s.sendWithKey("/kura/v1/scheduled-transactions", key, request)
	if replay.status != http.StatusCreated || replay.headers.Get("Idempotent-Replayed") != "true" {
		t.Fatalf("replay: %d %s", replay.status, replay.body)
	}
	s.expectProblem(s.sendWithKey("/kura/v1/scheduled-transactions", ids.NewV7().String(), request), http.StatusConflict, errcodes.AlreadyExists)

	taken := "taken-" + ids.NewV7().String()
	legs := []apitypes.Leg{
		{AccountID: s.payer, Direction: "debit", Amount: "1", Asset: "BRL"},
		{AccountID: s.payee, Direction: "credit", Amount: "1", Asset: "BRL"},
	}
	s.expect(s.postTransaction(ids.NewV7().String(), apitypes.CreateTransactionRequest{LedgerID: s.ledger.ID, ExternalID: &taken, Legs: &legs}), http.StatusCreated, nil)
	executeAt := time.Now().Add(scheduleLead)
	clash := s.buildTransfer("10", executeAt)
	clash.ExternalID = &taken
	scheduled := s.schedule(clash)
	waitUntilDue(executeAt)
	s.runDue(newScheduledPoster(t))

	var failureCode string
	s.queryTenant(&failureCode, `SELECT failure_code FROM scheduled_transactions WHERE id = $1`, scheduled.ID)
	if status, postings := s.readState(scheduled.ID); status != "failed" || postings != 0 || failureCode != string(errcodes.AlreadyExists.Code) {
		t.Fatalf("status %s, %d postings, failure %s; want failed with KURA-0025", status, postings, failureCode)
	}
}

func TestScheduledRouteIsPostedWithTheRouteVersionCurrentAtExecution(t *testing.T) {
	s := newScheduledAPI(t)
	oldBank, newBank := s.openAccount(false), s.openAccount(false)
	s.expect(s.send(http.MethodPost, s.routesPath(""), apitypes.CreateRouteRequest{Code: "pix.out", Legs: []apitypes.RouteLeg{paramLeg("payer", "debit", callAmount), fixedLeg("bank", oldBank, callAmount)}}), http.StatusCreated, nil)
	executeAt := time.Now().Add(scheduleLead)
	code, amount := "pix.out", "250"
	accounts := apitypes.AccountsByParam{"payer": s.payer}
	scheduled := s.schedule(apitypes.CreateScheduledTransactionRequest{
		LedgerID: s.ledger.ID, ExecuteAt: executeAt, RouteCode: &code, Amount: &amount, Accounts: &accounts,
	})
	if scheduled.RouteVersion != nil || scheduled.Legs != nil || *scheduled.Amount != "250" {
		t.Fatalf("scheduled = %+v, want the call as sent", scheduled)
	}
	s.expect(s.send(http.MethodPut, s.routesPath("/pix.out"), apitypes.UpdateRouteRequest{Legs: []apitypes.RouteLeg{paramLeg("payer", "debit", callAmount), fixedLeg("bank", newBank, callAmount)}}), http.StatusOK, nil)
	waitUntilDue(executeAt)

	s.runDue(newScheduledPoster(t))

	var got apitypes.ScheduledTransaction
	s.expect(s.send(http.MethodGet, "/kura/v1/scheduled-transactions/"+scheduled.ID.String()+"?min_version=2", nil), http.StatusOK, &got)
	if got.Status != apitypes.ScheduledTransactionStatusPosted || got.TransactionID == nil {
		t.Fatalf("scheduled = %+v", got)
	}
	var transaction apitypes.Transaction
	s.expect(s.send(http.MethodGet, "/kura/v1/transactions/"+got.TransactionID.String(), nil), http.StatusOK, &transaction)
	if transaction.RouteVersion == nil || *transaction.RouteVersion != 2 || transaction.Entries[1].AccountID != newBank {
		t.Fatalf("transaction = %+v, want route version 2 crediting the new bank", transaction)
	}
	if posted, _ := s.readPosted(newBank); posted != 250 {
		t.Fatalf("new bank has %d, want 250", posted)
	}

	var list apitypes.ScheduledTransactionList
	s.expect(s.send(http.MethodGet, "/kura/v1/scheduled-transactions?status=posted&ledger_id="+s.ledger.ID.String(), nil), http.StatusOK, &list)
	if len(list.Data) != 1 || list.Data[0].ID != scheduled.ID {
		t.Fatalf("list = %+v", list)
	}
	s.expect(s.send(http.MethodGet, "/kura/v1/scheduled-transactions?status=scheduled&ledger_id="+s.ledger.ID.String(), nil), http.StatusOK, &list)
	if len(list.Data) != 0 {
		t.Fatalf("scheduled list = %+v, want empty", list)
	}
}

func TestSchedulerWorkerPostsADueTransactionWithinOneInterval(t *testing.T) {
	const interval = 200 * time.Millisecond
	s := newScheduledAPI(t)
	worker, err := bootstrap.NewSchedulerWorker(s.db, fixedTenants{s.tenant},
		bootstrap.SchedulerOptions{Admission: newSharedAdmission(t), Scan: time.Hour, Interval: interval, Batch: 100, Logger: slog.New(slog.DiscardHandler)})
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
		status, _ := s.readState(scheduled.ID)
		if status != "scheduled" {
			break
		}
		if time.Since(executeAt) > 2*interval+time.Second {
			t.Fatalf("still scheduled %s after execute_at", time.Since(executeAt))
		}
		time.Sleep(20 * time.Millisecond)
	}
	if status, postings := s.readState(scheduled.ID); status != "posted" || postings != 1 {
		t.Fatalf("status %s with %d postings, want posted once", status, postings)
	}
}

func TestScheduledTransactionDueDuringASuspensionFailsAndDoesNotRunOnTheReturn(t *testing.T) {
	s := newScheduledAPI(t)
	poster := newScheduledPoster(t)
	executeAt := time.Now().Add(scheduleLead)
	missed := s.schedule(s.buildTransfer("100", executeAt))
	afterReturn := s.schedule(s.buildTransfer("40", executeAt.Add(2*time.Second)))
	_, versionBefore := s.readPosted(s.payer)
	suspendTenant(t, s.tenant)
	waitUntilDue(executeAt)

	s.expectProblem(s.cancel(missed.ID), http.StatusUnauthorized, errs.TenantNotResolved)
	s.runDue(poster)

	if status, postings := s.readState(missed.ID); status != "failed" || postings != 0 {
		t.Fatalf("status %s with %d postings, want failed and none", status, postings)
	}
	if posted, version := s.readPosted(s.payer); posted != 1000 || version != versionBefore {
		t.Fatalf("payer %d at version %d, want 1000 at %d", posted, version, versionBefore)
	}
	s.expectEventTypes(missed.ID, ledgerpg.ScheduledTransactionCreatedV1, ledgerpg.ScheduledTransactionFailedV1)

	setTenantStatus(t, s.tenant, tenancy.StatusActive)
	s.runDue(poster)
	if status, postings := s.readState(missed.ID); status != "failed" || postings != 0 {
		t.Fatalf("after the return: status %s with %d postings, want failed and none", status, postings)
	}
	var got apitypes.ScheduledTransaction
	s.expect(s.send(http.MethodGet, "/kura/v1/scheduled-transactions/"+missed.ID.String()+"?min_version=2", nil), http.StatusOK, &got)
	if got.Status != apitypes.ScheduledTransactionStatusFailed || got.Failure == nil || got.Failure.Code != string(errs.TenantNotResolved.Code) ||
		got.Failure.Detail == nil || *got.Failure.Detail != "tenant is suspended" {
		t.Fatalf("projected = %+v, want the reason of the suspension", got)
	}

	waitUntilDue(afterReturn.ExecuteAt)
	s.runDue(poster)
	s.expectPostedOnce(afterReturn.ID)
	if posted, _ := s.readPosted(s.payer); posted != 960 {
		t.Fatalf("payer %d, want 960", posted)
	}
}

func TestSuspensionRacingTheSchedulerPostsOnceOrFails(t *testing.T) {
	s := newScheduledAPI(t)
	executeAt := time.Now().Add(2 * time.Second)
	scheduled := make([]apitypes.ScheduledTransaction, 0, 40)
	for range 40 {
		scheduled = append(scheduled, s.schedule(s.buildTransfer("10", executeAt)))
	}
	first, second := newScheduledPoster(t), newScheduledPoster(t)
	waitUntilDue(executeAt)

	var wg sync.WaitGroup
	wg.Go(func() { s.runInParallel(first, second) })
	time.Sleep(30 * time.Millisecond)
	suspendTenant(t, s.tenant)
	wg.Wait()
	s.runInParallel(first, second)
	setTenantStatus(t, s.tenant, tenancy.StatusActive)
	s.runInParallel(first, second)

	posted := 0
	for _, item := range scheduled {
		switch status, postings := s.readState(item.ID); {
		case status == "posted" && postings == 1:
			posted++
			s.expectEventTypes(item.ID, ledgerpg.ScheduledTransactionCreatedV1, ledgerpg.ScheduledTransactionPostedV1)
		case status == "failed" && postings == 0:
			s.expectEventTypes(item.ID, ledgerpg.ScheduledTransactionCreatedV1, ledgerpg.ScheduledTransactionFailedV1)
		default:
			t.Fatalf("%s is %s with %d postings", item.ID, status, postings)
		}
	}
	if balance, _ := s.readPosted(s.payer); balance != int64(1000-10*posted) {
		t.Fatalf("payer %d after %d postings", balance, posted)
	}
	t.Logf("%d of %d posted before the suspension", posted, len(scheduled))
}
