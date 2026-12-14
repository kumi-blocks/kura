package httpapi

import (
	"context"
	"log/slog"
	"net/http"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-labs/kumi-core/go/errs"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"

	"github.com/kumi-labs/core-kura/internal/holders/command"
	"github.com/kumi-labs/core-kura/internal/holders/query"
	"github.com/kumi-labs/core-kura/internal/platform/httpkit"
)

const maxNameLength = 255

var holderTracer = otel.Tracer("github.com/kumi-labs/core-kura/internal/holders/httpapi")

type HolderUseCases struct {
	CreateHolder *command.CreateHolder
	GetHolder    *query.GetHolder
	ListHolders  *query.ListHolders
	UpdateHolder *command.UpdateHolder
}

type HolderRoutes struct {
	useCases HolderUseCases
	logger   *slog.Logger
}

func NewHolderRoutes(useCases HolderUseCases, logger *slog.Logger) *HolderRoutes {
	return &HolderRoutes{useCases: useCases, logger: logger}
}

// HolderReadRoutes serves the GETs of the module from the write database until Envoy sends every GET to the query-api.
type HolderReadRoutes struct {
	routes *HolderRoutes
}

func NewHolderReadRoutes(routes *HolderRoutes) *HolderReadRoutes {
	return &HolderReadRoutes{routes: routes}
}

func (h *HolderRoutes) CreateHolder(w http.ResponseWriter, r *http.Request, _ ledgerrest.CreateHolderParams) {
	h.serve(w, r, "create_holder", h.createHolder)
}

func (h *HolderReadRoutes) ListHolders(w http.ResponseWriter, r *http.Request, _ ledgerrest.ListHoldersParams) {
	h.routes.serve(w, r, "list_holders", h.routes.listHolders)
}

func (h *HolderReadRoutes) GetHolder(w http.ResponseWriter, r *http.Request, _ ledgerrest.HolderId, _ ledgerrest.GetHolderParams) {
	h.routes.serve(w, r, "get_holder", h.routes.getHolder)
}

func (h *HolderRoutes) UpdateHolder(w http.ResponseWriter, r *http.Request, _ ledgerrest.HolderId, _ ledgerrest.UpdateHolderParams) {
	h.serve(w, r, "update_holder", h.updateHolder)
}

func (h *HolderRoutes) serve(w http.ResponseWriter, r *http.Request, useCase string, fn func(w http.ResponseWriter, r *http.Request) error) {
	ctx, span := holderTracer.Start(r.Context(), "handler."+useCase, trace.WithSpanKind(trace.SpanKindServer))
	defer span.End()
	r = r.WithContext(ctx)
	err := httpkit.CheckQueryValues(r.URL.Query())
	if err == nil {
		err = fn(w, r)
	}
	if err != nil {
		if errs.HasCode(err, errs.Conflict) && r.Method == http.MethodGet {
			w.Header().Set("Retry-After", "1")
		}
		httpkit.WriteError(w, r, h.logger, err)
	}
}

func (h *HolderRoutes) respond(ctx context.Context, w http.ResponseWriter, status int, body any) error {
	if err := httpkit.WriteJSON(w, status, body); err != nil {
		h.logger.WarnContext(ctx, "write response failed", "error", err)
	}
	return nil
}
