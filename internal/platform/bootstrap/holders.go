package bootstrap

import (
	"log/slog"

	"github.com/kumi-labs/kumi-core/go/clock"
	"github.com/kumi-labs/kumi-core/go/ids"
	pgstore "github.com/kumi-labs/kumi-store/go/postgres"

	holderspg "github.com/kumi-labs/core-kura/internal/holders/adapters/postgres"
	"github.com/kumi-labs/core-kura/internal/holders/command"
	"github.com/kumi-labs/core-kura/internal/holders/httpapi"
)

const holdersSchemaSuffix = "holders"

func NewHolderRoutes(db *pgstore.DB, logger *slog.Logger) *httpapi.HolderRoutes {
	store := holderspg.NewStore(db)
	generator := ids.NewGenerator(clock.System())
	return httpapi.NewHolderRoutes(httpapi.HolderUseCases{
		CreateHolder: command.NewCreateHolder(store, store, store, generator),
		UpdateHolder: command.NewUpdateHolder(store, store, store),
	}, logger)
}
