//go:build integration

package integration

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-labs/kumi-store/go/postgres"

	"github.com/kumi-labs/core-kura/internal/platform/bootstrap"
	"github.com/kumi-labs/core-kura/internal/platform/httpkit"
)

func newWriteOnlyRouter(t *testing.T) http.Handler {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), shared.appURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	db := postgres.NewDB(pool, postgres.WithSchemaSuffixes("ledger", "catalog", "holders"))
	logger := slog.New(slog.DiscardHandler)
	return httpkit.NewRouter(logger, newAuthentication(t, sharedTenants.Resolver, logger), bootstrap.SelectServer(bootstrap.APIServer{
		CatalogRoutes:     bootstrap.NewCatalogRoutes(db, logger),
		HolderRoutes:      bootstrap.NewHolderRoutes(db, logger),
		TransactionRoutes: bootstrap.NewTransactionRoutes(db, logger),
		HoldRoutes:        bootstrap.NewHoldRoutes(db, logger),
		ReversalRoutes:    bootstrap.NewReversalRoutes(db, logger),
		FeeRoutes:         bootstrap.NewFeeRoutes(db, logger),
	}))
}

func TestWriteOnlyServerKeepsServingTheModuleGETs(t *testing.T) {
	f := newFeeAPI(t)
	f.expect(f.putFees("pix.out", ledgerrest.PutFeePackageRequest{Fees: []ledgerrest.Fee{buildFee("pix", f.revenue, buildTier("0", "10", 0))}}), http.StatusCreated, nil)
	holder := f.createHolder(generateCPF(), ledgerrest.Individual, "Maria")
	account := f.createAccount(ledgerrest.CreateAccountRequest{LedgerId: f.ledger.Id, Alias: "@held", Name: "Held", HolderId: &holder.Id})
	router := newWriteOnlyRouter(t)
	ledger := "/v1/ledgers/" + f.ledger.Id.String()
	served := []string{
		"/v1/ledgers",
		ledger,
		"/v1/assets",
		"/v1/assets/BRL",
		"/v1/accounts",
		"/v1/accounts/" + account.Id.String(),
		"/v1/holders",
		"/v1/holders/" + holder.Id.String(),
		"/v1/holders/" + holder.Id.String() + "/accounts",
		ledger + "/routes",
		ledger + "/routes/pix.out",
		ledger + "/routes/pix.out/versions/1",
		ledger + "/routes/pix.out/fees",
		ledger + "/routes/pix.out/fees/versions/1",
	}
	for _, path := range served {
		if status := f.getFrom(router, path); status != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", path, status)
		}
	}
	for _, path := range []string{"/v1/transactions", "/v1/holds", "/v1/accounts/" + account.Id.String() + "/balances"} {
		if status := f.getFrom(router, path); status != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404 on the write-only server", path, status)
		}
	}
}

func (a *catalogAPI) getFrom(router http.Handler, path string) int {
	a.t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	setToken(req, a.tenant)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec.Code
}
