package httpapi

import (
	"net/http"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-labs/kumi-core/go/page"

	"github.com/kumi-labs/core-kura/internal/catalog/command"
	"github.com/kumi-labs/core-kura/internal/catalog/contract"
	"github.com/kumi-labs/core-kura/internal/catalog/query"
	"github.com/kumi-labs/core-kura/internal/platform/contractkit"

	"github.com/kumi-labs/core-kura/internal/platform/httpkit"
)

func (c *CatalogRoutes) createLedger(w http.ResponseWriter, r *http.Request) error {
	if err := httpkit.CheckIdempotencyKey(r); err != nil {
		return err
	}
	var body ledgerrest.CreateLedgerRequest
	if err := httpkit.DecodeBody(w, r, &body, "name"); err != nil {
		return err
	}
	var problems httpkit.FieldErrors
	problems.CheckLength("name", body.Name, 1, maxNameLength)
	problems.CheckMetadata(body.Metadata)
	if err := problems.ToError(); err != nil {
		return err
	}
	ledger, err := c.useCases.CreateLedger.Execute(r.Context(), command.CreateLedgerInput{Name: body.Name, Metadata: httpkit.ReadMetadata(body.Metadata)})
	if err != nil {
		return err
	}
	return c.respond(r.Context(), w, http.StatusCreated, contract.ToLedger(ledger))
}

func (c *CatalogRoutes) getLedger(w http.ResponseWriter, r *http.Request) error {
	id, err := httpkit.ReadPathID(r, "ledger_id")
	if err != nil {
		return err
	}
	minVersion, err := httpkit.ReadMinVersion(r)
	if err != nil {
		return err
	}
	ledger, err := c.useCases.GetLedger.Execute(r.Context(), query.GetLedgerInput{ID: id, MinVersion: minVersion})
	if err != nil {
		return err
	}
	return c.respond(r.Context(), w, http.StatusOK, contract.ToLedger(ledger))
}

func (c *CatalogRoutes) listLedgers(w http.ResponseWriter, r *http.Request) error {
	req, err := page.ParseQuery(r.URL.Query(), nil)
	if err != nil {
		return err
	}
	result, err := c.useCases.ListLedgers.Execute(r.Context(), req)
	if err != nil {
		return err
	}
	list := ledgerrest.LedgerList{Data: make([]ledgerrest.Ledger, 0, len(result.Items)), Page: contractkit.ToPage(result.Info())}
	for _, ledger := range result.Items {
		list.Data = append(list.Data, contract.ToLedger(ledger))
	}
	return c.respond(r.Context(), w, http.StatusOK, list)
}
