package bootstrap

import (
	"log/slog"
	"net/http"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	pgstore "github.com/kumi-blocks/libs/kumi-store/go/postgres"

	catalogpg "github.com/kumi-blocks/kura/internal/catalog/adapters/postgres"
	feespg "github.com/kumi-blocks/kura/internal/fees/adapters/postgres"
	"github.com/kumi-blocks/kura/internal/fees/command"
	"github.com/kumi-blocks/kura/internal/fees/httpapi"
	"github.com/kumi-blocks/kura/internal/idempotency"
)

var (
	putFeePackageIdempotency        = idempotency.Operation{Name: "PUT /v1/ledgers/{ledger_id}/routes/{route_code}/fees", HashVersion: "kura.put_fee_package.v1\n", Status: http.StatusOK}
	deactivateFeePackageIdempotency = idempotency.Operation{Name: "DELETE /v1/ledgers/{ledger_id}/routes/{route_code}/fees", HashVersion: "kura.deactivate_fee_package.v1\n", Status: http.StatusOK}
)

func NewFeeRoutes(db *pgstore.DB, logger *slog.Logger) *httpapi.FeeRoutes {
	store := feespg.NewStore(db, catalogpg.NewPostingRules())
	generator := ids.NewGenerator(clock.System())
	return httpapi.NewFeeRoutes(httpapi.FeeUseCases{
		PutFeePackage:        idempotency.NewCommand(store, putFeePackageIdempotency, command.NewPutFeePackage(store, store, store, generator).Execute),
		DeactivateFeePackage: idempotency.NewCommand(store, deactivateFeePackageIdempotency, command.NewDeactivateFeePackage(store, store, store, generator).Execute),
	}, logger)
}
