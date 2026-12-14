package httpapi

import (
	"context"
	"log/slog"
	"net/http"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"

	"github.com/kumi-labs/core-kura/internal/catalog/command"
	"github.com/kumi-labs/core-kura/internal/catalog/query"

	"github.com/kumi-labs/core-kura/internal/platform/httpkit"
)

var catalogTracer = otel.Tracer("github.com/kumi-labs/core-kura/internal/catalog/httpapi")

type CatalogUseCases struct {
	CreateLedger       *command.CreateLedger
	GetLedger          *query.GetLedger
	ListLedgers        *query.ListLedgers
	CreateAsset        *command.CreateAsset
	GetAsset           *query.GetAsset
	ListAssets         *query.ListAssets
	CreateAccount      *command.CreateAccount
	GetAccount         *query.GetAccount
	ListAccounts       *query.ListAccounts
	ListHolderAccounts *query.ListHolderAccounts
	UpdateAccount      *command.UpdateAccount
	SetOverdraftLimit  *command.SetOverdraftLimit
	CreateRoute        *command.CreateRoute
	UpdateRoute        *command.UpdateRoute
	DeactivateRoute    *command.DeactivateRoute
	GetRoute           *query.GetRoute
	ListRoutes         *query.ListRoutes
}

type CatalogRoutes struct {
	useCases CatalogUseCases
	logger   *slog.Logger
}

func NewCatalogRoutes(useCases CatalogUseCases, logger *slog.Logger) *CatalogRoutes {
	return &CatalogRoutes{useCases: useCases, logger: logger}
}

// CatalogReadRoutes serves the GETs of the module from the write database until Envoy sends every GET to the query-api.
type CatalogReadRoutes struct {
	routes *CatalogRoutes
}

func NewCatalogReadRoutes(routes *CatalogRoutes) *CatalogReadRoutes {
	return &CatalogReadRoutes{routes: routes}
}

func (c *CatalogRoutes) CreateLedger(w http.ResponseWriter, r *http.Request, _ ledgerrest.CreateLedgerParams) {
	c.serve(w, r, "create_ledger", c.createLedger)
}

func (c *CatalogReadRoutes) ListLedgers(w http.ResponseWriter, r *http.Request, _ ledgerrest.ListLedgersParams) {
	c.routes.serve(w, r, "list_ledgers", c.routes.listLedgers)
}

func (c *CatalogReadRoutes) GetLedger(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.GetLedgerParams) {
	c.routes.serve(w, r, "get_ledger", c.routes.getLedger)
}

func (c *CatalogRoutes) CreateAsset(w http.ResponseWriter, r *http.Request, _ ledgerrest.CreateAssetParams) {
	c.serve(w, r, "create_asset", c.createAsset)
}

func (c *CatalogReadRoutes) ListAssets(w http.ResponseWriter, r *http.Request, _ ledgerrest.ListAssetsParams) {
	c.routes.serve(w, r, "list_assets", c.routes.listAssets)
}

func (c *CatalogReadRoutes) GetAsset(w http.ResponseWriter, r *http.Request, _ ledgerrest.AssetCodePath, _ ledgerrest.GetAssetParams) {
	c.routes.serve(w, r, "get_asset", c.routes.getAsset)
}

func (c *CatalogRoutes) CreateAccount(w http.ResponseWriter, r *http.Request, _ ledgerrest.CreateAccountParams) {
	c.serve(w, r, "create_account", c.createAccount)
}

func (c *CatalogReadRoutes) ListAccounts(w http.ResponseWriter, r *http.Request, _ ledgerrest.ListAccountsParams) {
	c.routes.serve(w, r, "list_accounts", c.routes.listAccounts)
}

func (c *CatalogReadRoutes) GetAccount(w http.ResponseWriter, r *http.Request, _ ledgerrest.AccountId, _ ledgerrest.GetAccountParams) {
	c.routes.serve(w, r, "get_account", c.routes.getAccount)
}

func (c *CatalogRoutes) UpdateAccount(w http.ResponseWriter, r *http.Request, _ ledgerrest.AccountId, _ ledgerrest.UpdateAccountParams) {
	c.serve(w, r, "update_account", c.updateAccount)
}

func (c *CatalogReadRoutes) ListHolderAccounts(w http.ResponseWriter, r *http.Request, _ ledgerrest.HolderId, _ ledgerrest.ListHolderAccountsParams) {
	c.routes.serve(w, r, "list_holder_accounts", c.routes.listHolderAccounts)
}

func (c *CatalogRoutes) SetOverdraftLimit(w http.ResponseWriter, r *http.Request, _ ledgerrest.AccountId, _ ledgerrest.AssetCodePath, _ ledgerrest.SetOverdraftLimitParams) {
	c.serve(w, r, "set_overdraft_limit", c.setOverdraftLimit)
}

func (c *CatalogRoutes) CreateRoute(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.CreateRouteParams) {
	c.serve(w, r, "create_route", c.createRoute)
}

func (c *CatalogReadRoutes) ListRoutes(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.ListRoutesParams) {
	c.routes.serve(w, r, "list_routes", c.routes.listRoutes)
}

func (c *CatalogReadRoutes) GetRoute(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.RouteCodePath, _ ledgerrest.GetRouteParams) {
	c.routes.serve(w, r, "get_route", c.routes.getRoute)
}

func (c *CatalogRoutes) UpdateRoute(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.RouteCodePath, _ ledgerrest.UpdateRouteParams) {
	c.serve(w, r, "update_route", c.updateRoute)
}

func (c *CatalogRoutes) DeactivateRoute(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.RouteCodePath, _ ledgerrest.DeactivateRouteParams) {
	c.serve(w, r, "deactivate_route", c.deactivateRoute)
}

func (c *CatalogReadRoutes) GetRouteVersion(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.RouteCodePath, _ ledgerrest.RouteVersionPath) {
	c.routes.serve(w, r, "get_route_version", c.routes.getRouteVersion)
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
		if isProjectionBehind(err) && r.Method == http.MethodGet {
			w.Header().Set("Retry-After", "1")
		}
		httpkit.WriteError(w, r, c.logger, err)
	}
}

func (c *CatalogRoutes) respond(ctx context.Context, w http.ResponseWriter, status int, body any) error {
	if err := httpkit.WriteJSON(w, status, body); err != nil {
		c.logger.WarnContext(ctx, "write response failed", "error", err)
	}
	return nil
}
