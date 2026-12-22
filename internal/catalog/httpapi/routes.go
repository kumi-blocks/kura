package httpapi

import (
	"log/slog"

	"github.com/kumi-blocks/kura/internal/catalog/command"
	"github.com/kumi-blocks/kura/internal/catalog/domain"
	"github.com/kumi-blocks/kura/internal/idempotency"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

type CatalogUseCases struct {
	CreateLedger      *idempotency.Command[command.CreateLedgerInput, domain.Ledger]
	CreateAsset       *idempotency.Command[command.CreateAssetInput, domain.Asset]
	CreateAccount     *idempotency.Command[command.CreateAccountInput, domain.Account]
	UpdateAccount     *idempotency.Command[command.UpdateAccountInput, domain.Account]
	SetOverdraftLimit *idempotency.Command[command.SetOverdraftLimitInput, domain.BalanceSnapshot]
	CreateRoute       *idempotency.Command[command.CreateRouteInput, domain.Route]
	UpdateRoute       *idempotency.Command[command.UpdateRouteInput, domain.Route]
	DeactivateRoute   *idempotency.Command[command.DeactivateRouteInput, domain.Route]
}

// CatalogRoutes are the catalog writes. Creating a ledger is the administrative creation an expired license refuses
// (ADR 04); the rest of the catalog keeps working.
type CatalogRoutes struct {
	useCases CatalogUseCases
	license  httpkit.LicenseGate
	logger   *slog.Logger
}

func NewCatalogRoutes(useCases CatalogUseCases, license httpkit.LicenseGate, logger *slog.Logger) *CatalogRoutes {
	return &CatalogRoutes{useCases: useCases, license: license, logger: logger}
}
