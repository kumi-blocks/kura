package httpapi

import (
	"log/slog"
	"net/http"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-labs/kumi-core/go/errs"

	"github.com/kumi-labs/core-kura/internal/platform/httpkit"
)

// UnimplementedQueryRoutes are the contract operations the read model does not answer yet. Bootstrap leaves them
// unwired, so their routes are not registered and answer 404 like any unknown route.
type UnimplementedQueryRoutes struct {
	logger *slog.Logger
}

func (u *UnimplementedQueryRoutes) ListTransactions(w http.ResponseWriter, r *http.Request, _ ledgerrest.ListTransactionsParams) {
	u.writeNotFound(w, r)
}

func (u *UnimplementedQueryRoutes) ListHolds(w http.ResponseWriter, r *http.Request, _ ledgerrest.ListHoldsParams) {
	u.writeNotFound(w, r)
}

func (u *UnimplementedQueryRoutes) GetHold(w http.ResponseWriter, r *http.Request, _ ledgerrest.HoldId, _ ledgerrest.GetHoldParams) {
	u.writeNotFound(w, r)
}

func (u *UnimplementedQueryRoutes) writeNotFound(w http.ResponseWriter, r *http.Request) {
	httpkit.WriteError(w, r, u.logger, errs.Newf(errs.NotFound, "route %s %s does not exist", r.Method, r.URL.Path))
}
