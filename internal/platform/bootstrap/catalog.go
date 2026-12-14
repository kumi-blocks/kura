package bootstrap

import (
	"log/slog"

	"github.com/kumi-labs/kumi-core/go/clock"
	"github.com/kumi-labs/kumi-core/go/ids"
	pgstore "github.com/kumi-labs/kumi-store/go/postgres"

	catalogpg "github.com/kumi-labs/core-kura/internal/catalog/adapters/postgres"
	"github.com/kumi-labs/core-kura/internal/catalog/command"
	"github.com/kumi-labs/core-kura/internal/catalog/httpapi"
	"github.com/kumi-labs/core-kura/internal/catalog/query"
	holderspg "github.com/kumi-labs/core-kura/internal/holders/adapters/postgres"
)

func NewCatalogRoutes(db *pgstore.DB, logger *slog.Logger) *httpapi.CatalogRoutes {
	store := catalogpg.NewStore(db)
	useCases := buildCatalogUseCases(store, ids.NewGenerator(clock.System()))
	useCases.ListHolderAccounts = query.NewListHolderAccounts(holderspg.NewStore(db), store)
	return httpapi.NewCatalogRoutes(useCases, logger)
}

func buildCatalogUseCases(store *catalogpg.Store, generator *ids.Generator) httpapi.CatalogUseCases {
	return httpapi.CatalogUseCases{
		CreateLedger:      command.NewCreateLedger(store, store, store, generator),
		GetLedger:         query.NewGetLedger(store),
		ListLedgers:       query.NewListLedgers(store),
		CreateAsset:       command.NewCreateAsset(store, store, store, generator),
		GetAsset:          query.NewGetAsset(store),
		ListAssets:        query.NewListAssets(store),
		CreateAccount:     command.NewCreateAccount(store, store, store, generator),
		GetAccount:        query.NewGetAccount(store),
		ListAccounts:      query.NewListAccounts(store),
		UpdateAccount:     command.NewUpdateAccount(store, store, store, store),
		SetOverdraftLimit: command.NewSetOverdraftLimit(store, store, store, store, generator),
		CreateRoute:       command.NewCreateRoute(store, store, store, generator),
		UpdateRoute:       command.NewUpdateRoute(store, store, store, generator),
		DeactivateRoute:   command.NewDeactivateRoute(store, store, store, generator),
		GetRoute:          query.NewGetRoute(store),
		ListRoutes:        query.NewListRoutes(store),
	}
}
