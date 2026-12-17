package bootstrap

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

func TestEveryRegisteredRouteHasAPermission(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	var reached string
	probe := func(http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reached = r.Pattern
			w.WriteHeader(http.StatusNoContent)
		})
	}
	router := httpkit.NewRouter(logger, probe, &APIServer{
		TransactionRoutes: NewTransactionRoutes(nil, logger), HoldRoutes: NewHoldRoutes(nil, logger), ReversalRoutes: NewReversalRoutes(nil, logger),
		CatalogRoutes: NewCatalogRoutes(nil, logger), HolderRoutes: NewHolderRoutes(nil, logger), FeeRoutes: NewFeeRoutes(nil, logger), QueryRoutes: NewQueryRoutes(nil, logger),
	})
	for pattern := range httpkit.RoutePermissions {
		method, path, _ := strings.Cut(pattern, " ")
		path = strings.NewReplacer("{", "", "}", "").Replace(path)
		reached = ""
		router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(method, path, nil))
		if reached != pattern && reached != "/ledger/v1/" {
			t.Errorf("%s reached route %q, which has another permission", pattern, reached)
		}
	}
}
