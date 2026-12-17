package bootstrap

import (
	"log/slog"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	pgstore "github.com/kumi-blocks/libs/kumi-store/go/postgres"

	catalogpg "github.com/kumi-blocks/kura/internal/catalog/adapters/postgres"
	feespg "github.com/kumi-blocks/kura/internal/fees/adapters/postgres"
	"github.com/kumi-blocks/kura/internal/fees/command"
	"github.com/kumi-blocks/kura/internal/fees/httpapi"
)

func NewFeeRoutes(db *pgstore.DB, logger *slog.Logger) *httpapi.FeeRoutes {
	store := feespg.NewStore(db, catalogpg.NewPostingRules())
	generator := ids.NewGenerator(clock.System())
	return httpapi.NewFeeRoutes(httpapi.FeeUseCases{
		PutFeePackage:        command.NewPutFeePackage(store, store, store, generator),
		DeactivateFeePackage: command.NewDeactivateFeePackage(store, store, store, generator),
	}, logger)
}
