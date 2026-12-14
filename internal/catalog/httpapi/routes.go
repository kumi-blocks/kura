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

func (c *CatalogRoutes) CreateLedger(w http.ResponseWriter, r *http.Request, _ ledgerrest.CreateLedgerParams) {
	c.serve(w, r, "create_ledger", c.createLedger)
}

func (c *CatalogRoutes) ListLedgers(w http.ResponseWriter, r *http.Request, _ ledgerrest.ListLedgersParams) {
	c.serve(w, r, "list_ledgers", c.listLedgers)
}

func (c *CatalogRoutes) GetLedger(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.GetLedgerParams) {
	c.serve(w, r, "get_ledger", c.getLedger)
}

func (c *CatalogRoutes) CreateAsset(w http.ResponseWriter, r *http.Request, _ ledgerrest.CreateAssetParams) {
	c.serve(w, r, "create_asset", c.createAsset)
}

func (c *CatalogRoutes) ListAssets(w http.ResponseWriter, r *http.Request, _ ledgerrest.ListAssetsParams) {
	c.serve(w, r, "list_assets", c.listAssets)
}

func (c *CatalogRoutes) GetAsset(w http.ResponseWriter, r *http.Request, _ ledgerrest.AssetCodePath, _ ledgerrest.GetAssetParams) {
	c.serve(w, r, "get_asset", c.getAsset)
}

func (c *CatalogRoutes) CreateAccount(w http.ResponseWriter, r *http.Request, _ ledgerrest.CreateAccountParams) {
	c.serve(w, r, "create_account", c.createAccount)
}

func (c *CatalogRoutes) ListAccounts(w http.ResponseWriter, r *http.Request, _ ledgerrest.ListAccountsParams) {
	c.serve(w, r, "list_accounts", c.listAccounts)
}

func (c *CatalogRoutes) GetAccount(w http.ResponseWriter, r *http.Request, _ ledgerrest.AccountId, _ ledgerrest.GetAccountParams) {
	c.serve(w, r, "get_account", c.getAccount)
}

func (c *CatalogRoutes) UpdateAccount(w http.ResponseWriter, r *http.Request, _ ledgerrest.AccountId, _ ledgerrest.UpdateAccountParams) {
	c.serve(w, r, "update_account", c.updateAccount)
}

func (c *CatalogRoutes) ListHolderAccounts(w http.ResponseWriter, r *http.Request, _ ledgerrest.HolderId, _ ledgerrest.ListHolderAccountsParams) {
	c.serve(w, r, "list_holder_accounts", c.listHolderAccounts)
}

func (c *CatalogRoutes) SetOverdraftLimit(w http.ResponseWriter, r *http.Request, _ ledgerrest.AccountId, _ ledgerrest.AssetCodePath, _ ledgerrest.SetOverdraftLimitParams) {
	c.serve(w, r, "set_overdraft_limit", c.setOverdraftLimit)
}

func (c *CatalogRoutes) CreateRoute(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.CreateRouteParams) {
	c.serve(w, r, "create_route", c.createRoute)
}

func (c *CatalogRoutes) ListRoutes(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.ListRoutesParams) {
	c.serve(w, r, "list_routes", c.listRoutes)
}

func (c *CatalogRoutes) GetRoute(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.RouteCodePath, _ ledgerrest.GetRouteParams) {
	c.serve(w, r, "get_route", c.getRoute)
}

func (c *CatalogRoutes) UpdateRoute(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.RouteCodePath, _ ledgerrest.UpdateRouteParams) {
	c.serve(w, r, "update_route", c.updateRoute)
}

func (c *CatalogRoutes) DeactivateRoute(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.RouteCodePath, _ ledgerrest.DeactivateRouteParams) {
	c.serve(w, r, "deactivate_route", c.deactivateRoute)
}

func (c *CatalogRoutes) GetRouteVersion(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.RouteCodePath, _ ledgerrest.RouteVersionPath) {
	c.serve(w, r, "get_route_version", c.getRouteVersion)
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
