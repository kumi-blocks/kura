package bootstrap

import (
	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"

	cataloghttp "github.com/kumi-labs/core-kura/internal/catalog/httpapi"
	feeshttp "github.com/kumi-labs/core-kura/internal/fees/httpapi"
	holdershttp "github.com/kumi-labs/core-kura/internal/holders/httpapi"
	ledgerhttp "github.com/kumi-labs/core-kura/internal/ledger/httpapi"
	"github.com/kumi-labs/core-kura/internal/platform/httpkit"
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
}

var _ ledgerrest.ServerInterface = (*APIServer)(nil)

// WriteOnlyServer is the ledger-api without the query surface: it keeps serving the module GETs from the write
// database while Envoy still sends some GETs there. It goes away once Envoy routes every GET to the query-api.
type WriteOnlyServer struct {
	httpkit.NotServed
	*ledgerhttp.TransactionRoutes
	*ledgerhttp.HoldRoutes
	*ledgerhttp.ReversalRoutes
	*cataloghttp.CatalogRoutes
	*cataloghttp.CatalogReadRoutes
	*holdershttp.HolderRoutes
	*holdershttp.HolderReadRoutes
	*feeshttp.FeeRoutes
	*feeshttp.FeeReadRoutes
}

var _ ledgerrest.ServerInterface = (*WriteOnlyServer)(nil)

func newWriteOnlyServer(server APIServer) *WriteOnlyServer {
	return &WriteOnlyServer{
		TransactionRoutes: server.TransactionRoutes,
		HoldRoutes:        server.HoldRoutes,
		ReversalRoutes:    server.ReversalRoutes,
		CatalogRoutes:     server.CatalogRoutes,
		CatalogReadRoutes: cataloghttp.NewCatalogReadRoutes(server.CatalogRoutes),
		HolderRoutes:      server.HolderRoutes,
		HolderReadRoutes:  holdershttp.NewHolderReadRoutes(server.HolderRoutes),
		FeeRoutes:         server.FeeRoutes,
		FeeReadRoutes:     feeshttp.NewFeeReadRoutes(server.FeeRoutes),
	}
}

// SelectServer picks the server for the wired surfaces: without the query surface, the write-only server.
func SelectServer(server APIServer) ledgerrest.ServerInterface {
	if server.QueryRoutes == nil && server.CatalogRoutes != nil {
		return newWriteOnlyServer(server)
	}
	return &server
}
