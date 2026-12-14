package bootstrap

import (
	"log/slog"

	"github.com/kumi-labs/kumi-core/go/clock"
	"github.com/kumi-labs/kumi-core/go/ids"
	pgstore "github.com/kumi-labs/kumi-store/go/postgres"

	catalogpg "github.com/kumi-labs/core-kura/internal/catalog/adapters/postgres"
	feespg "github.com/kumi-labs/core-kura/internal/fees/adapters/postgres"
	"github.com/kumi-labs/core-kura/internal/fees/command"
	"github.com/kumi-labs/core-kura/internal/fees/httpapi"
	"github.com/kumi-labs/core-kura/internal/fees/query"
)

func NewFeeRoutes(db *pgstore.DB, logger *slog.Logger) *httpapi.FeeRoutes {
	store := feespg.NewStore(db, catalogpg.NewPostingRules())
	generator := ids.NewGenerator(clock.System())
	return httpapi.NewFeeRoutes(httpapi.FeeUseCases{
		PutFeePackage:        command.NewPutFeePackage(store, store, store, generator),
		DeactivateFeePackage: command.NewDeactivateFeePackage(store, store, store, generator),
		GetFeePackage:        query.NewGetFeePackage(store),
	}, logger)
}
