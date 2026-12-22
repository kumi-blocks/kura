package bootstrap

import (
	"log/slog"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	pgstore "github.com/kumi-blocks/libs/kumi-store/go/postgres"

	holderspg "github.com/kumi-blocks/kura/internal/holders/adapters/postgres"
	"github.com/kumi-blocks/kura/internal/holders/command"
	"github.com/kumi-blocks/kura/internal/holders/httpapi"
)

const holdersSchemaSuffix = "holders"

func NewHolderRoutes(db *pgstore.DB, logger *slog.Logger) *httpapi.HolderRoutes {
	store := holderspg.NewStore(db)
	generator := ids.NewGenerator(clock.System())
	return httpapi.NewHolderRoutes(httpapi.HolderUseCases{
		CreateHolder: command.NewIdempotentCreateHolder(store, store, command.NewCreateHolder(store, store, store, generator)),
		UpdateHolder: command.NewIdempotentUpdateHolder(store, store, command.NewUpdateHolder(store, store, store)),
	}, logger)
}
