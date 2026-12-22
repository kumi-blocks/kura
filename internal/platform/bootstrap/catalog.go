package bootstrap

import (
	"log/slog"
	"net/http"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	pgstore "github.com/kumi-blocks/libs/kumi-store/go/postgres"

	catalogpg "github.com/kumi-blocks/kura/internal/catalog/adapters/postgres"
	"github.com/kumi-blocks/kura/internal/catalog/command"
	"github.com/kumi-blocks/kura/internal/catalog/httpapi"
	"github.com/kumi-blocks/kura/internal/idempotency"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

var (
	createLedgerIdempotency      = idempotency.Operation{Name: "POST /v1/ledgers", HashVersion: "kura.create_ledger.v1\n", Status: http.StatusCreated}
	createAssetIdempotency       = idempotency.Operation{Name: "POST /v1/assets", HashVersion: "kura.create_asset.v1\n", Status: http.StatusCreated}
	createAccountIdempotency     = idempotency.Operation{Name: "POST /v1/accounts", HashVersion: "kura.create_account.v1\n", Status: http.StatusCreated}
	updateAccountIdempotency     = idempotency.Operation{Name: "PATCH /v1/accounts/{account_id}", HashVersion: "kura.update_account.v1\n", Status: http.StatusOK}
	setOverdraftLimitIdempotency = idempotency.Operation{Name: "PUT /v1/accounts/{account_id}/balances/{asset}", HashVersion: "kura.set_overdraft_limit.v1\n", Status: http.StatusOK}
	createRouteIdempotency       = idempotency.Operation{Name: "POST /v1/ledgers/{ledger_id}/routes", HashVersion: "kura.create_route.v1\n", Status: http.StatusCreated}
	updateRouteIdempotency       = idempotency.Operation{Name: "PUT /v1/ledgers/{ledger_id}/routes/{route_code}", HashVersion: "kura.update_route.v1\n", Status: http.StatusOK}
	deactivateRouteIdempotency   = idempotency.Operation{Name: "DELETE /v1/ledgers/{ledger_id}/routes/{route_code}", HashVersion: "kura.deactivate_route.v1\n", Status: http.StatusOK}
)

func NewCatalogRoutes(db *pgstore.DB, license httpkit.LicenseGate, logger *slog.Logger) *httpapi.CatalogRoutes {
	store := catalogpg.NewStore(db)
	return httpapi.NewCatalogRoutes(buildCatalogUseCases(store, ids.NewGenerator(clock.System())), license, logger)
}

func buildCatalogUseCases(store *catalogpg.Store, generator *ids.Generator) httpapi.CatalogUseCases {
	return httpapi.CatalogUseCases{
		CreateLedger:      idempotency.NewCommand(store, createLedgerIdempotency, command.NewCreateLedger(store, store, store, generator).Execute),
		CreateAsset:       idempotency.NewCommand(store, createAssetIdempotency, command.NewCreateAsset(store, store, store, generator).Execute),
		CreateAccount:     idempotency.NewCommand(store, createAccountIdempotency, command.NewCreateAccount(store, store, store, generator).Execute),
		UpdateAccount:     idempotency.NewCommand(store, updateAccountIdempotency, command.NewUpdateAccount(store, store, store, store).Execute),
		SetOverdraftLimit: idempotency.NewCommand(store, setOverdraftLimitIdempotency, command.NewSetOverdraftLimit(store, store, store, store, generator).Execute),
		CreateRoute:       idempotency.NewCommand(store, createRouteIdempotency, command.NewCreateRoute(store, store, store, generator).Execute),
		UpdateRoute:       idempotency.NewCommand(store, updateRouteIdempotency, command.NewUpdateRoute(store, store, store, generator).Execute),
		DeactivateRoute:   idempotency.NewCommand(store, deactivateRouteIdempotency, command.NewDeactivateRoute(store, store, store, generator).Execute),
	}
}
