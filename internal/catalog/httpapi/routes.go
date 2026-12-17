package httpapi

import (
	"log/slog"

	"github.com/kumi-blocks/kura/internal/catalog/command"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

type CatalogUseCases struct {
	CreateLedger      *command.CreateLedger
	CreateAsset       *command.CreateAsset
	CreateAccount     *command.CreateAccount
	UpdateAccount     *command.UpdateAccount
	SetOverdraftLimit *command.SetOverdraftLimit
	CreateRoute       *command.CreateRoute
	UpdateRoute       *command.UpdateRoute
	DeactivateRoute   *command.DeactivateRoute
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
