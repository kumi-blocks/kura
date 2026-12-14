package bootstrap

import (
	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"

	cataloghttp "github.com/kumi-labs/core-kura/internal/catalog/httpapi"
	feeshttp "github.com/kumi-labs/core-kura/internal/fees/httpapi"
	holdershttp "github.com/kumi-labs/core-kura/internal/holders/httpapi"
	ledgerhttp "github.com/kumi-labs/core-kura/internal/ledger/httpapi"
	projectionhttp "github.com/kumi-labs/core-kura/internal/projection/httpapi"
)

// APIServer implements every operation of the Kura contract with the handlers of the modules. A nil handler is not
// served: each surface wires only its own modules (KURA_API_SURFACES).
type APIServer struct {
	*ledgerhttp.TransactionRoutes
	*ledgerhttp.HoldRoutes
	*ledgerhttp.ReversalRoutes
	*cataloghttp.CatalogRoutes
	*holdershttp.HolderRoutes
	*feeshttp.FeeRoutes
	*projectionhttp.QueryRoutes
	*projectionhttp.UnimplementedQueryRoutes
}

var _ ledgerrest.ServerInterface = (*APIServer)(nil)
