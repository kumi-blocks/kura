//go:build integration

package integration

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"

	"github.com/kumi-blocks/kura/internal/apitypes"
	catalogpg "github.com/kumi-blocks/kura/internal/catalog/adapters/postgres"
	"github.com/kumi-blocks/kura/internal/catalog/command"
	"github.com/kumi-blocks/kura/internal/catalog/domain"
	"github.com/kumi-blocks/kura/internal/errcodes"
	"github.com/kumi-blocks/kura/internal/idempotency"
	idempotencypg "github.com/kumi-blocks/kura/internal/idempotency/postgres"
	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
)

const crashOperation = "test crash"

func (a *catalogAPI) sendKeyed(method, path, key, body string) catalogResponse {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Idempotency-Key", key)
	setToken(req, a.tenant)
	rec := httptest.NewRecorder()
	a.router.ServeHTTP(rec, req)
	return catalogResponse{status: rec.Code, body: rec.Body.Bytes(), headers: rec.Header()}
}

func (r catalogResponse) isReplay() bool {
	return r.headers.Get("Idempotent-Replayed") == "true"
}

func (a *catalogAPI) countRows(sql string, args ...any) int {
	a.t.Helper()
	conn := connect(a.t, shared.appURL)
	defer func() { _ = conn.Close(context.Background()) }()
	var count int
	if err := beginScoped(a.t, conn, productSchema, a.tenant.ID.String()).QueryRow(context.Background(), sql, args...).Scan(&count); err != nil {
		a.t.Fatal(err)
	}
	return count
}

func TestEveryWriteRunsOncePerIdempotencyKey(t *testing.T) {
	f := newFeeAPI(t)
	account := f.openAccount(true).String()
	holder := f.createHolder(generateCPF(), apitypes.Individual, "Maria").ID.String()
	cpf, unique := generateCPF(), ids.NewV7().String()
	assetCode := "T" + strings.ToUpper(strings.ReplaceAll(unique, "-", "")[20:32])
	legs := `[{"name":"payer","account_param":"payer","direction":"debit","asset":"BRL","amount":{"source":"amount"}},` +
		`{"name":"bank","account_id":"` + f.settlement.String() + `","direction":"credit","asset":"BRL","amount":{"source":"amount"}}]`
	buildFees := func(fixed string) string {
		return `{"fees":[{"name":"pix","asset":"BRL","debit":{"account_param":"payer"},"credit":{"account_id":"` + f.revenue.String() + `"},"tiers":[{"from_amount":"0","fixed":"` + fixed + `"}]}]}`
	}
	cases := []struct {
		name, method, path, body, otherBody string
		status                              int
	}{
		{"createLedger", http.MethodPost, "/kura/v1/ledgers", `{"name":"` + unique + `"}`, `{"name":"other"}`, http.StatusCreated},
		{"createAsset", http.MethodPost, "/kura/v1/assets", `{"code":"` + assetCode + `","name":"A","scale":2}`, `{"code":"` + assetCode + `","name":"A","scale":3}`, http.StatusCreated},
		{"createHolder", http.MethodPost, "/kura/v1/holders", `{"document":"` + cpf + `","type":"individual","name":"Ana"}`, `{"document":"` + generateCPF() + `","type":"individual","name":"Ana"}`, http.StatusCreated},
		{"updateHolder", http.MethodPatch, "/kura/v1/holders/" + holder, `{"name":"Maria Silva"}`, `{"name":"Maria Souza"}`, http.StatusOK},
		{"createAccount", http.MethodPost, "/kura/v1/accounts", `{"ledger_id":"` + f.ledger.ID.String() + `","alias":"@` + unique + `","name":"A"}`, `{"ledger_id":"` + f.ledger.ID.String() + `","alias":"@` + unique + `","name":"B"}`, http.StatusCreated},
		{"updateAccount", http.MethodPatch, "/kura/v1/accounts/" + account, `{"name":"renamed"}`, `{"name":"again"}`, http.StatusOK},
		{"setOverdraftLimit", http.MethodPut, "/kura/v1/accounts/" + account + "/balances/BRL", `{"overdraft_limit":"500"}`, `{"overdraft_limit":"600"}`, http.StatusOK},
		{"createRoute", http.MethodPost, f.routesPath(""), `{"code":"ted.out","legs":` + legs + `}`, `{"code":"ted.in","legs":` + legs + `}`, http.StatusCreated},
		{"updateRoute", http.MethodPut, f.routesPath("/ted.out"), `{"description":"second","legs":` + legs + `}`, `{"description":"third","legs":` + legs + `}`, http.StatusOK},
		{"putFeePackage created", http.MethodPut, f.feesPath("ted.out", ""), buildFees("10"), buildFees("20"), http.StatusCreated},
		{"putFeePackage updated", http.MethodPut, f.feesPath("ted.out", ""), buildFees("30"), buildFees("40"), http.StatusOK},
		{"deactivateFeePackage", http.MethodDelete, f.feesPath("ted.out", ""), "", "", http.StatusOK},
		{"deactivateRoute", http.MethodDelete, f.routesPath("/ted.out"), "", "", http.StatusOK},
	}
	for _, tc := range cases {
		key := ids.NewV7().String()
		first := f.sendKeyed(tc.method, tc.path, key, tc.body)
		if first.status != tc.status || first.isReplay() {
			t.Fatalf("%s: %d, replayed %v: %s", tc.name, first.status, first.isReplay(), first.body)
		}
		events := f.countRows(`SELECT count(*) FROM outbox`)
		again := f.sendKeyed(tc.method, tc.path, key, tc.body)
		if again.status != tc.status || !again.isReplay() || !bytes.Equal(again.body, first.body) {
			t.Fatalf("%s again: %d, replayed %v: %s, want %s", tc.name, again.status, again.isReplay(), again.body, first.body)
		}
		if tc.otherBody != "" {
			f.expectProblem(f.sendKeyed(tc.method, tc.path, key, tc.otherBody), http.StatusUnprocessableEntity, errs.IdempotencyKeyReused)
		}
		if got := f.countRows(`SELECT count(*) FROM outbox`); got != events {
			t.Fatalf("%s: the repeats recorded %d events", tc.name, got-events)
		}
	}
	if leaked := f.countRows(`SELECT count(*) FROM idempotency_keys WHERE convert_from(response_body, 'UTF8') LIKE ANY ($1)`, []string{"%" + cpf + "%", "%Ana%", "%Maria%"}); leaked != 0 {
		t.Fatalf("%d kept answers have holder data", leaked)
	}
}

func TestARefusedWriteIsReplayedAndAFreeValueNeedsANewKey(t *testing.T) {
	api := newCatalogAPI(t)
	name, key := ids.NewV7().String(), ids.NewV7().String()
	api.createLedger(name)
	for _, wantReplay := range []bool{false, true} {
		response := api.sendKeyed(http.MethodPost, "/kura/v1/ledgers", key, `{"name":"`+name+`"}`)
		api.expectProblem(response, http.StatusConflict, errcodes.AlreadyExists)
		if response.isReplay() != wantReplay {
			t.Fatalf("replayed = %v, want %v", response.isReplay(), wantReplay)
		}
	}
}

func TestConcurrentRepeatsOfAKeyWriteOnce(t *testing.T) {
	f := newFeeAPI(t)
	const repeats = 12
	key, path := ids.NewV7().String(), f.feesPath("pix.out", "")
	body := `{"fees":[{"name":"pix","asset":"BRL","debit":{"account_param":"payer"},"credit":{"account_id":"` + f.revenue.String() + `"},"tiers":[{"from_amount":"0","fixed":"10"}]}]}`
	responses := make([]catalogResponse, repeats)
	var wg sync.WaitGroup
	for i := range repeats {
		wg.Go(func() { responses[i] = f.sendKeyed(http.MethodPut, path, key, body) })
	}
	wg.Wait()

	written := 0
	for _, response := range responses {
		switch {
		case response.status == http.StatusCreated && !response.isReplay():
			written++
		case response.status == http.StatusCreated:
		default:
			f.expectProblem(response, http.StatusConflict, errs.IdempotencyInProgress)
		}
	}
	if written != 1 {
		t.Fatalf("%d requests wrote, want 1", written)
	}
	if versions := f.countRows(`SELECT count(*) FROM fee_packages WHERE ledger_id = $1`, f.ledger.ID); versions != 1 {
		t.Fatalf("%d versions published, want 1", versions)
	}
	if last := f.sendKeyed(http.MethodPut, path, key, body); last.status != http.StatusCreated || !last.isReplay() {
		t.Fatalf("after the race: %d, replayed %v", last.status, last.isReplay())
	}
}

func TestAWriteThatDiesBeforeItsAnswerIsKeptLeavesNothing(t *testing.T) {
	api := newCatalogAPI(t)
	store := catalogpg.NewStore(api.db)
	create := command.NewCreateLedger(store, store, store, ids.NewGenerator(clock.System()))
	operation := idempotency.Operation{Name: crashOperation, HashVersion: "test.v1\n", Status: http.StatusCreated}
	name, key := ids.NewV7().String(), ids.NewV7().String()

	dying, die := context.WithCancel(tenancy.WithTenant(context.Background(), api.tenant))
	interrupted := idempotency.NewCommand(store, operation, func(ctx context.Context, in command.CreateLedgerInput) (domain.Ledger, error) {
		ledger, err := create.Execute(ctx, in)
		die()
		return ledger, err
	})
	if _, _, err := interrupted.Execute(dying, key, command.CreateLedgerInput{Name: name}); err == nil {
		t.Fatal("the interrupted write answered")
	}
	if ledgers := api.countRows(`SELECT count(*) FROM ledgers WHERE name = $1`, name); ledgers != 0 {
		t.Fatalf("%d ledgers after the interrupted write, want 0", ledgers)
	}

	retried := idempotency.NewCommand(store, operation, create.Execute)
	first, replayed, err := retried.Execute(tenancy.WithTenant(context.Background(), api.tenant), key, command.CreateLedgerInput{Name: name})
	if err != nil || replayed {
		t.Fatalf("retry: replayed %v, %v", replayed, err)
	}
	again, replayed, err := retried.Execute(tenancy.WithTenant(context.Background(), api.tenant), key, command.CreateLedgerInput{Name: name})
	if err != nil || !replayed || again.ID != first.ID {
		t.Fatalf("retry of a lost answer: %s, replayed %v, %v; want %s", again.ID, replayed, err, first.ID)
	}
}

func TestTenantsDoNotShareIdempotencyKeys(t *testing.T) {
	api := newCatalogAPI(t)
	other := *api
	other.tenant = tenantB
	key, body := ids.NewV7().String(), `{"name":"`+ids.NewV7().String()+`"}`
	for _, a := range []*catalogAPI{api, &other} {
		if response := a.sendKeyed(http.MethodPost, "/kura/v1/ledgers", key, body); response.status != http.StatusCreated || response.isReplay() {
			t.Fatalf("tenant %s: %d, replayed %v: %s", a.tenant.ID, response.status, response.isReplay(), response.body)
		}
	}
}

func TestPurgeWorkerDeletesOnlyTheExpiredKeysOfItsTenants(t *testing.T) {
	api := newCatalogAPI(t)
	other := *api
	other.tenant = tenantB
	operation := "purge " + ids.NewV7().String()
	insert := `INSERT INTO idempotency_keys (tenant_id, operation, key, request_hash, response_status, response_body, expires_at)
SELECT $1, $2, 'k' || n, sha256('body'), 201, '{}', now() + make_interval(hours => $3) FROM generate_series(1, 5) n`
	api.execTenant(insert, api.tenant.ID, operation+" expired", -1)
	api.execTenant(insert, api.tenant.ID, operation+" kept", 1)
	other.execTenant(insert, other.tenant.ID, operation+" expired", -1)

	pool, err := pgxpool.New(context.Background(), shared.jobsURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	db := postgres.NewDB(pool, postgres.WithSchema(productSchema, "ledger"))
	if purged, err := idempotencypg.NewPurger(db, 2).PurgeTenant(context.Background(), api.tenant); err != nil || purged < 5 {
		t.Fatalf("purged %d, %v", purged, err)
	}
	count := `SELECT count(*) FROM idempotency_keys WHERE operation = $1`
	got := []int{api.countRows(count, operation+" expired"), api.countRows(count, operation+" kept"), other.countRows(count, operation+" expired")}
	if !slices.Equal(got, []int{0, 5, 5}) {
		t.Fatalf("expired, kept, of another tenant = %v, want [0 5 5]", got)
	}

	worker := bootstrap.NewIdempotencyPurgeWorker(db, fixedTenants{other.tenant},
		bootstrap.IdempotencyPurgeOptions{Scan: time.Hour, Interval: 50 * time.Millisecond, Batch: 100, Logger: slog.New(slog.DiscardHandler)})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- worker.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	for deadline := time.Now().Add(10 * time.Second); other.countRows(count, operation+" expired") != 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the worker did not delete the expired keys")
		}
	}
}
