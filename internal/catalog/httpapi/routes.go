package httpapi

import (
	"context"
	"log/slog"
	"net/http"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"

	"github.com/kumi-labs/core-kura/internal/catalog/command"

	"github.com/kumi-labs/core-kura/internal/platform/httpkit"
)

var catalogTracer = otel.Tracer("github.com/kumi-labs/core-kura/internal/catalog/httpapi")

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

type CatalogRoutes struct {
	useCases CatalogUseCases
	logger   *slog.Logger
}

func NewCatalogRoutes(useCases CatalogUseCases, logger *slog.Logger) *CatalogRoutes {
	return &CatalogRoutes{useCases: useCases, logger: logger}
}

func (c *CatalogRoutes) CreateLedger(w http.ResponseWriter, r *http.Request, _ ledgerrest.CreateLedgerParams) {
	c.serve(w, r, "create_ledger", c.createLedger)
}

func (c *CatalogRoutes) CreateAsset(w http.ResponseWriter, r *http.Request, _ ledgerrest.CreateAssetParams) {
	c.serve(w, r, "create_asset", c.createAsset)
}

func (c *CatalogRoutes) CreateAccount(w http.ResponseWriter, r *http.Request, _ ledgerrest.CreateAccountParams) {
	c.serve(w, r, "create_account", c.createAccount)
}

func (c *CatalogRoutes) UpdateAccount(w http.ResponseWriter, r *http.Request, _ ledgerrest.AccountId, _ ledgerrest.UpdateAccountParams) {
	c.serve(w, r, "update_account", c.updateAccount)
}

func (c *CatalogRoutes) SetOverdraftLimit(w http.ResponseWriter, r *http.Request, _ ledgerrest.AccountId, _ ledgerrest.AssetCodePath, _ ledgerrest.SetOverdraftLimitParams) {
	c.serve(w, r, "set_overdraft_limit", c.setOverdraftLimit)
}

func (c *CatalogRoutes) CreateRoute(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.CreateRouteParams) {
	c.serve(w, r, "create_route", c.createRoute)
}

func (c *CatalogRoutes) UpdateRoute(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.RouteCodePath, _ ledgerrest.UpdateRouteParams) {
	c.serve(w, r, "update_route", c.updateRoute)
}

func (c *CatalogRoutes) DeactivateRoute(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.RouteCodePath, _ ledgerrest.DeactivateRouteParams) {
	c.serve(w, r, "deactivate_route", c.deactivateRoute)
}

func (c *CatalogRoutes) serve(w http.ResponseWriter, r *http.Request, useCase string, fn func(w http.ResponseWriter, r *http.Request) error) {
	ctx, span := catalogTracer.Start(r.Context(), "handler."+useCase, trace.WithSpanKind(trace.SpanKindServer))
	defer span.End()
	r = r.WithContext(ctx)
	err := httpkit.CheckQueryValues(r.URL.Query())
	if err == nil {
		err = fn(w, r)
	}
	if err != nil {
		httpkit.WriteError(w, r, c.logger, err)
	}
}

func (c *CatalogRoutes) respond(ctx context.Context, w http.ResponseWriter, status int, body any) error {
	if err := httpkit.WriteJSON(w, status, body); err != nil {
		c.logger.WarnContext(ctx, "write response failed", "error", err)
	}
	return nil
}
