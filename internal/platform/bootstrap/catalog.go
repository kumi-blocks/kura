package bootstrap

import (
	"log/slog"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	pgstore "github.com/kumi-blocks/libs/kumi-store/go/postgres"

	catalogpg "github.com/kumi-blocks/kura/internal/catalog/adapters/postgres"
	"github.com/kumi-blocks/kura/internal/catalog/command"
	"github.com/kumi-blocks/kura/internal/catalog/httpapi"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

func NewCatalogRoutes(db *pgstore.DB, license httpkit.LicenseGate, logger *slog.Logger) *httpapi.CatalogRoutes {
	store := catalogpg.NewStore(db)
	return httpapi.NewCatalogRoutes(buildCatalogUseCases(store, ids.NewGenerator(clock.System())), license, logger)
}

func buildCatalogUseCases(store *catalogpg.Store, generator *ids.Generator) httpapi.CatalogUseCases {
	return httpapi.CatalogUseCases{
		CreateLedger:      command.NewCreateLedger(store, store, store, generator),
		CreateAsset:       command.NewCreateAsset(store, store, store, generator),
		CreateAccount:     command.NewCreateAccount(store, store, store, generator),
		UpdateAccount:     command.NewUpdateAccount(store, store, store, store),
		SetOverdraftLimit: command.NewSetOverdraftLimit(store, store, store, store, generator),
		CreateRoute:       command.NewCreateRoute(store, store, store, generator),
		UpdateRoute:       command.NewUpdateRoute(store, store, store, generator),
		DeactivateRoute:   command.NewDeactivateRoute(store, store, store, generator),
	}
}
