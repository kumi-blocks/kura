//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	ledgerrest "github.com/kumi-blocks/kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"

	ledgerpg "github.com/kumi-blocks/kura/internal/ledger/adapters/postgres"
	"github.com/kumi-blocks/kura/internal/ledger/command"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/kura/internal/ledger/httpapi"
	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

type holdAPI struct {
	*transactionAPI
	payer, payee ids.UUID
}

func newHoldAPI(t *testing.T) *holdAPI {
	t.Helper()
	api := newTransactionAPI(t)
	resolver := sharedTenants.Resolver
	pool, err := pgxpool.New(context.Background(), shared.appURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	db := postgres.NewDB(pool, postgres.WithSchemaSuffixes("ledger", "catalog"))
	logger := slog.New(slog.DiscardHandler)
	store := bootstrap.NewPostingStore(db)
	c := clock.System()
	api.router = httpkit.NewRouter(logger, newAuthentication(t, resolver, logger), &bootstrap.APIServer{
		TransactionRoutes: httpapi.NewTransactionRoutes(logger, command.NewCreateTransaction(store, c), command.NewSimulateFees(store, c)),
		HoldRoutes:        httpapi.NewHoldRoutes(logger, command.NewCreateHold(store, c), command.NewCommitHold(store, c), command.NewCancelHold(store, c)),
		ReversalRoutes:    httpapi.NewReversalRoutes(logger, command.NewReverseTransaction(store, c)),
	})
	h := &holdAPI{transactionAPI: api}
	funding := api.openAccount("active", true)
	h.payer, h.payee = api.openAccount("active", false), api.openAccount("active", false)
	if rec := api.post(ids.NewV7().String(), buildLegJSON(funding, "debit", "1000"), buildLegJSON(h.payer, "credit", "1000")); rec.Code != http.StatusCreated {
		t.Fatalf("fund: %d %s", rec.Code, rec.Body.String())
	}
	return h
}

func (h *holdAPI) send(path, key, body string) *httptest.ResponseRecorder {
	h.t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	setToken(req, h.tenant)
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

func (h *holdAPI) createHold(key, amount, extra string) *httptest.ResponseRecorder {
	h.t.Helper()
	body := `{"ledger_id":"` + h.ledgerID.String() + `","account_id":"` + h.payer.String() + `","amount":"` + amount + `","asset":"BRL"` + extra + `}`
	return h.send("/ledger/v1/holds", key, body)
}

func (h *holdAPI) commitHold(holdID fmt.Stringer, key string, legs ...string) *httptest.ResponseRecorder {
	h.t.Helper()
	return h.send("/ledger/v1/holds/"+holdID.String()+"/commit", key, `{"description":"Capture","legs":[`+strings.Join(legs, ",")+`]}`)
}

func (h *holdAPI) cancelHold(holdID fmt.Stringer, key string) *httptest.ResponseRecorder {
	h.t.Helper()
	return h.send("/ledger/v1/holds/"+holdID.String()+"/cancel", key, "")
}

func (h *holdAPI) placeHold(extra string) ledgerrest.Hold {
	h.t.Helper()
	rec := h.createHold(ids.NewV7().String(), "300", extra)
	if rec.Code != http.StatusCreated {
		h.t.Fatalf("create hold: %d %s", rec.Code, rec.Body.String())
	}
	return decodeBody[ledgerrest.Hold](h.t, rec)
}

func (h *holdAPI) readBalance(account ids.UUID) (posted, onHold, version int64) {
	h.t.Helper()
	tx := beginScoped(h.t, connect(h.t, shared.appURL), tenantSchemaB, h.tenant.ID.String())
	err := tx.QueryRow(context.Background(), `SELECT posted, on_hold, version FROM balances WHERE account_id = $1 AND asset_code = 'BRL' AND balance_key = 'default'`, account).
		Scan(&posted, &onHold, &version)
	if err != nil {
		h.t.Fatal(err)
	}
	return posted, onHold, version
}

func (h *holdAPI) listOutbox(aggregateID string) []string {
	h.t.Helper()
	tx := beginScoped(h.t, connect(h.t, shared.appURL), tenantSchemaB, h.tenant.ID.String())
	rows, err := tx.Query(context.Background(), `SELECT event_type || ' ' || topic || ' v' || aggregate_version FROM outbox WHERE aggregate_id = $1 ORDER BY aggregate_version`, aggregateID)
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	var events []string
	for rows.Next() {
		var event string
		if err := rows.Scan(&event); err != nil {
			h.t.Fatal(err)
		}
		events = append(events, event)
	}
	return events
}

func decodeBody[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %s: %v", rec.Body.String(), err)
	}
	return out
}

func expectEvents(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("outbox has %q, want %q", got, want)
	}
}

func expectCommitted(t *testing.T, hold ledgerrest.Hold, result ledgerrest.CommitHoldResult, amount string) {
	t.Helper()
	if result.Hold.Status != ledgerrest.HoldStatusCommitted || result.Hold.CommittedAmount != amount || result.Hold.Version != 2 ||
		result.Hold.SettledAt == nil || result.Hold.TransactionId == nil || *result.Hold.TransactionId != result.Transaction.Id {
		t.Fatalf("unexpected hold: %+v", result.Hold)
	}
	if result.Transaction.Type != ledgerrest.HoldCommit || result.Transaction.HoldId == nil || *result.Transaction.HoldId != hold.Id {
		t.Fatalf("unexpected transaction: %+v", result.Transaction)
	}
}

func TestCreateHoldReservesAndReplays(t *testing.T) {
	h := newHoldAPI(t)
	key := ids.NewV7().String()

	first := h.createHold(key, "300", `,"external_id":"auth-`+key+`"`)
	if first.Code != http.StatusCreated || first.Header().Get("Idempotent-Replayed") != "" {
		t.Fatalf("create: %d %s", first.Code, first.Body.String())
	}
	hold := decodeBody[ledgerrest.Hold](t, first)
	if hold.Status != ledgerrest.HoldStatusPending || hold.Amount != "300" || hold.CommittedAmount != "0" || hold.Version != 1 || hold.BalanceVersion != 2 {
		t.Fatalf("unexpected hold: %+v", hold)
	}
	if posted, onHold, version := h.readBalance(h.payer); posted != 1000 || onHold != 300 || version != 2 {
		t.Fatalf("balance is %d posted, %d on hold, version %d", posted, onHold, version)
	}

	replay := h.createHold(key, "300", `,"external_id":"auth-`+key+`"`)
	if replay.Code != http.StatusCreated || replay.Header().Get("Idempotent-Replayed") != "true" || replay.Body.String() != first.Body.String() {
		t.Fatalf("replay: %d %q %s", replay.Code, replay.Header().Get("Idempotent-Replayed"), replay.Body.String())
	}
	h.expectProblem(h.createHold(key, "301", ""), errs.IdempotencyKeyReused)
	h.expectProblem(h.createHold(ids.NewV7().String(), "1", `,"external_id":"auth-`+key+`"`), errs.Conflict)
	h.expectProblem(h.createHold(ids.NewV7().String(), "701", ""), domain.ErrInsufficientFunds)
	h.expectProblem(h.createHold("", "1", ""), errs.IdempotencyKeyRequired)
	h.expectProblem(h.createHold(ids.NewV7().String(), "1", `,"expires_at":"2020-01-01T00:00:00Z"`), errs.ValidationFailed)

	expectEvents(t, h.listOutbox(hold.Id.String()), ledgerpg.HoldCreatedV1+" "+ledgerpg.HoldTopicV1+" v1")
}

func TestPartialCommitPostsAndReleasesTheRemainder(t *testing.T) {
	h := newHoldAPI(t)
	hold := h.placeHold("")
	key := ids.NewV7().String()

	first := h.commitHold(hold.Id, key, buildLegJSON(h.payer, "debit", "180"), buildLegJSON(h.payee, "credit", "180"))
	if first.Code != http.StatusOK {
		t.Fatalf("commit: %d %s", first.Code, first.Body.String())
	}
	result := decodeBody[ledgerrest.CommitHoldResult](t, first)
	expectCommitted(t, hold, result, "180")
	if posted, onHold, version := h.readBalance(h.payer); posted != 820 || onHold != 0 || version != 3 || result.Hold.BalanceVersion != 3 {
		t.Fatalf("payer is %d posted, %d on hold, version %d; hold balance_version %d", posted, onHold, version, result.Hold.BalanceVersion)
	}
	if posted, _, _ := h.readBalance(h.payee); posted != 180 {
		t.Fatalf("payee has %d, want 180", posted)
	}

	replay := h.commitHold(hold.Id, key, buildLegJSON(h.payer, "debit", "180"), buildLegJSON(h.payee, "credit", "180"))
	if replay.Code != http.StatusOK || replay.Header().Get("Idempotent-Replayed") != "true" || replay.Body.String() != first.Body.String() {
		t.Fatalf("replay: %d %s", replay.Code, replay.Body.String())
	}
	h.expectProblem(h.commitHold(hold.Id, ids.NewV7().String(), buildLegJSON(h.payer, "debit", "1"), buildLegJSON(h.payee, "credit", "1")),
		domain.ErrHoldAlreadySettled)
	h.expectProblem(h.cancelHold(hold.Id, ids.NewV7().String()), domain.ErrHoldAlreadySettled)

	expectEvents(t, h.listOutbox(hold.Id.String()),
		ledgerpg.HoldCreatedV1+" "+ledgerpg.HoldTopicV1+" v1",
		ledgerpg.HoldCommittedV1+" "+ledgerpg.HoldTopicV1+" v2")
	expectEvents(t, h.listOutbox(result.Transaction.Id.String()), ledgerpg.TransactionCreatedV1+" "+ledgerpg.TransactionTopicV1+" v1")
}

func TestTotalCommitTakesTheWholeHold(t *testing.T) {
	h := newHoldAPI(t)
	hold := h.placeHold("")

	h.expectProblem(h.commitHold(hold.Id, ids.NewV7().String(), buildLegJSON(h.payer, "debit", "301"), buildLegJSON(h.payee, "credit", "301")),
		domain.ErrCommitExceedsHold)
	h.expectProblem(h.commitHold(hold.Id, ids.NewV7().String(), buildLegJSON(h.payee, "debit", "1"), buildLegJSON(h.payer, "credit", "1")),
		errs.ValidationFailed)
	rec := h.commitHold(hold.Id, ids.NewV7().String(), buildLegJSON(h.payer, "debit", "300"), buildLegJSON(h.payee, "credit", "300"))
	if rec.Code != http.StatusOK {
		t.Fatalf("commit: %d %s", rec.Code, rec.Body.String())
	}
	expectCommitted(t, hold, decodeBody[ledgerrest.CommitHoldResult](t, rec), "300")
	if posted, onHold, _ := h.readBalance(h.payer); posted != 700 || onHold != 0 {
		t.Fatalf("payer is %d posted, %d on hold", posted, onHold)
	}
}

func TestCancelReleasesTheHold(t *testing.T) {
	h := newHoldAPI(t)
	hold := h.placeHold("")
	key := ids.NewV7().String()

	first := h.cancelHold(hold.Id, key)
	if first.Code != http.StatusOK {
		t.Fatalf("cancel: %d %s", first.Code, first.Body.String())
	}
	canceled := decodeBody[ledgerrest.Hold](t, first)
	if canceled.CancelReason == nil || *canceled.CancelReason != ledgerrest.Requested {
		t.Fatalf("cancel_reason %v, want requested", canceled.CancelReason)
	}
	if canceled.Status != ledgerrest.HoldStatusCanceled || canceled.CommittedAmount != "0" || canceled.Version != 2 || canceled.BalanceVersion != 3 || canceled.SettledAt == nil {
		t.Fatalf("unexpected hold: %+v", canceled)
	}
	if posted, onHold, version := h.readBalance(h.payer); posted != 1000 || onHold != 0 || version != 3 {
		t.Fatalf("payer is %d posted, %d on hold, version %d", posted, onHold, version)
	}
	replay := h.cancelHold(hold.Id, key)
	if replay.Code != http.StatusOK || replay.Header().Get("Idempotent-Replayed") != "true" || replay.Body.String() != first.Body.String() {
		t.Fatalf("replay: %d %s", replay.Code, replay.Body.String())
	}
	h.expectProblem(h.commitHold(hold.Id, ids.NewV7().String(), buildLegJSON(h.payer, "debit", "1"), buildLegJSON(h.payee, "credit", "1")),
		domain.ErrHoldAlreadySettled)
	h.expectProblem(h.cancelHold(ids.NewV7(), ids.NewV7().String()), errs.NotFound)

	expectEvents(t, h.listOutbox(hold.Id.String()),
		ledgerpg.HoldCreatedV1+" "+ledgerpg.HoldTopicV1+" v1",
		ledgerpg.HoldCanceledV1+" "+ledgerpg.HoldTopicV1+" v2")
}

func TestCommitOfExpiredHoldCancelsIt(t *testing.T) {
	h := newHoldAPI(t)
	expiresAt := time.Now().Add(300 * time.Millisecond).UTC().Format(time.RFC3339Nano)
	hold := h.placeHold(`,"expires_at":"` + expiresAt + `"`)
	if hold.ExpiresAt == nil {
		t.Fatal("expires_at was not stored")
	}
	time.Sleep(time.Until(*hold.ExpiresAt) + 50*time.Millisecond)

	key := ids.NewV7().String()
	h.expectProblem(h.commitHold(hold.Id, key, buildLegJSON(h.payer, "debit", "100"), buildLegJSON(h.payee, "credit", "100")),
		domain.ErrHoldAlreadySettled)
	replay := h.commitHold(hold.Id, key, buildLegJSON(h.payer, "debit", "100"), buildLegJSON(h.payee, "credit", "100"))
	h.expectProblem(replay, domain.ErrHoldAlreadySettled)
	if replay.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatal("refused commit was not replayed")
	}
	if posted, onHold, _ := h.readBalance(h.payer); posted != 1000 || onHold != 0 {
		t.Fatalf("payer is %d posted, %d on hold", posted, onHold)
	}
	expectEvents(t, h.listOutbox(hold.Id.String()),
		ledgerpg.HoldCreatedV1+" "+ledgerpg.HoldTopicV1+" v1",
		ledgerpg.HoldExpiredV1+" "+ledgerpg.HoldTopicV1+" v2")
}
