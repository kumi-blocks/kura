//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
	"github.com/kumi-blocks/kura/internal/ledger/httpapi"
	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

type transactionAPI struct {
	t        *testing.T
	router   http.Handler
	tenant   tenancy.Tenant
	ledgerID ids.UUID
}

func newTransactionAPI(t *testing.T) *transactionAPI {
	t.Helper()
	resolver := sharedTenants.Resolver
	tenant := sharedTenants.FindTenant(t, tenantSchemaB)
	pool, err := pgxpool.New(context.Background(), shared.appURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	db := postgres.NewDB(pool, postgres.WithSchemaSuffixes("ledger", "catalog"))
	logger := slog.New(slog.DiscardHandler)
	create := command.NewCreateTransaction(bootstrap.NewPostingStore(db), clock.System())
	router := httpkit.NewRouter(logger, newAuthentication(t, resolver, logger), &bootstrap.APIServer{
		TransactionRoutes: httpapi.NewTransactionRoutes(logger, create, nil),
	})
	api := &transactionAPI{t: t, router: router, tenant: tenant, ledgerID: ids.NewV7()}
	api.exec(`INSERT INTO ledgers (id, tenant_id, name) VALUES ($1, $2, $3)`, api.ledgerID, tenant.ID, "tx-"+api.ledgerID.String())
	api.exec(`INSERT INTO assets (id, tenant_id, code, name, scale) VALUES ($1, $2, 'BRL', 'Real', 2) ON CONFLICT (tenant_id, code) DO NOTHING`, ids.NewV7(), tenant.ID)
	return api
}

func (a *transactionAPI) exec(sql string, args ...any) {
	a.t.Helper()
	ctx := context.Background()
	tx := beginScoped(a.t, connect(a.t, shared.appURL), tenantSchemaB, a.tenant.ID.String())
	if _, err := tx.Exec(ctx, sql, args...); err != nil {
		a.t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		a.t.Fatal(err)
	}
}

func (a *transactionAPI) openAccount(status string, allowOverdraft bool) ids.UUID {
	a.t.Helper()
	id := ids.NewV7()
	a.exec(`INSERT INTO accounts (id, tenant_id, ledger_id, alias, status, allow_overdraft) VALUES ($1, $2, $3, $4, $5, $6)`,
		id, a.tenant.ID, a.ledgerID, "@"+id.String(), status, allowOverdraft)
	return id
}

func (a *transactionAPI) post(key string, legs ...string) *httptest.ResponseRecorder {
	a.t.Helper()
	body := `{"ledger_id":"` + a.ledgerID.String() + `","description":"Transfer","legs":[` + strings.Join(legs, ",") + `]}`
	req := httptest.NewRequest(http.MethodPost, "/ledger/v1/transactions", strings.NewReader(body))
	setToken(req, a.tenant)
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	a.router.ServeHTTP(rec, req)
	return rec
}

func buildLegJSON(account ids.UUID, direction, amount string) string {
	return `{"account_id":"` + account.String() + `","direction":"` + direction + `","amount":"` + amount + `","asset":"BRL"}`
}

func (a *transactionAPI) expectProblem(rec *httptest.ResponseRecorder, code errs.Definition) {
	a.t.Helper()
	var problem errs.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil || problem.Code != code.Code || rec.Code != code.Status {
		a.t.Fatalf("got %d %s, want %d %s", rec.Code, rec.Body.String(), code.Status, code.Code)
	}
}

func (a *transactionAPI) countOutbox(aggregateID string) (count int, eventType, topic string) {
	a.t.Helper()
	tx := beginScoped(a.t, connect(a.t, shared.appURL), tenantSchemaB, a.tenant.ID.String())
	err := tx.QueryRow(context.Background(),
		`SELECT count(*), coalesce(min(event_type), ''), coalesce(min(topic), '') FROM outbox WHERE aggregate_id = $1`, aggregateID).
		Scan(&count, &eventType, &topic)
	if err != nil {
		a.t.Fatal(err)
	}
	return count, eventType, topic
}

func TestPostTransactionWritesEntriesAndEvent(t *testing.T) {
	api := newTransactionAPI(t)
	funding, payer, payee := api.openAccount("active", true), api.openAccount("active", false), api.openAccount("active", false)
	if rec := api.post(ids.NewV7().String(), buildLegJSON(funding, "debit", "1000"), buildLegJSON(payer, "credit", "1000")); rec.Code != http.StatusCreated {
		t.Fatalf("fund: %d %s", rec.Code, rec.Body.String())
	}

	key := ids.NewV7().String()
	first := api.post(key, buildLegJSON(payer, "debit", "400"), buildLegJSON(payee, "credit", "400"))
	if first.Code != http.StatusCreated || first.Header().Get("Idempotent-Replayed") != "" {
		t.Fatalf("post: %d %s", first.Code, first.Body.String())
	}
	var created ledgerrest.Transaction
	if err := json.Unmarshal(first.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	payerEntry := created.Entries[0]
	if *payerEntry.BalanceBefore != "1000" || *payerEntry.BalanceAfter != "600" || *payerEntry.Version != 2 || payerEntry.BalanceKey != "default" {
		t.Fatalf("unexpected payer entry: %+v", payerEntry)
	}

	replay := api.post(key, buildLegJSON(payer, "debit", "400"), buildLegJSON(payee, "credit", "400"))
	if replay.Code != http.StatusCreated || replay.Header().Get("Idempotent-Replayed") != "true" || replay.Body.String() != first.Body.String() {
		t.Fatalf("replay: %d %q %s", replay.Code, replay.Header().Get("Idempotent-Replayed"), replay.Body.String())
	}
	api.expectProblem(api.post(key, buildLegJSON(payer, "debit", "401"), buildLegJSON(payee, "credit", "401")), errs.IdempotencyKeyReused)

	count, eventType, topic := api.countOutbox(created.Id.String())
	if count != 1 || eventType != ledgerpg.TransactionCreatedV1 || topic != ledgerpg.TransactionTopicV1 {
		t.Fatalf("outbox has %d rows of %q on %q", count, eventType, topic)
	}
}

func TestPostTransactionRefusesBusinessRules(t *testing.T) {
	api := newTransactionAPI(t)
	payer, payee := api.openAccount("active", false), api.openAccount("active", false)
	blocked, closed := api.openAccount("blocked", false), api.openAccount("closed", false)

	key := ids.NewV7().String()
	api.expectProblem(api.post(key, buildLegJSON(payer, "debit", "1"), buildLegJSON(payee, "credit", "1")), domain.ErrInsufficientFunds)
	replayed := api.post(key, buildLegJSON(payer, "debit", "1"), buildLegJSON(payee, "credit", "1"))
	api.expectProblem(replayed, domain.ErrInsufficientFunds)
	if replayed.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatal("refused request was not replayed")
	}
	api.expectProblem(api.post(ids.NewV7().String(), buildLegJSON(payee, "debit", "1"), buildLegJSON(blocked, "credit", "1")),
		catalogapi.ErrAccountBlocked)
	api.expectProblem(api.post(ids.NewV7().String(), buildLegJSON(payee, "debit", "1"), buildLegJSON(closed, "credit", "1")),
		catalogapi.ErrAccountClosed)
	api.expectProblem(api.post(ids.NewV7().String(), buildLegJSON(payer, "debit", "2"), buildLegJSON(payee, "credit", "1")),
		domain.ErrUnbalancedTransaction)
	api.expectProblem(api.post("", buildLegJSON(payer, "debit", "1"), buildLegJSON(payee, "credit", "1")), errs.IdempotencyKeyRequired)
}
