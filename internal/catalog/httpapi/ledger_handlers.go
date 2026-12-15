package httpapi

import (
	"net/http"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"

	"github.com/kumi-labs/core-kura/internal/catalog/command"
	"github.com/kumi-labs/core-kura/internal/catalog/contract"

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
	checkTimezone(&problems, body.Timezone)
	problems.CheckMetadata(body.Metadata)
	if err := problems.ToError(); err != nil {
		return err
	}
	ledger, err := c.useCases.CreateLedger.Execute(r.Context(), command.CreateLedgerInput{
		Name: body.Name, Timezone: readOptionalString(body.Timezone), Metadata: httpkit.ReadMetadata(body.Metadata),
	})
	if err != nil {
		return err
	}
	return c.respond(r.Context(), w, http.StatusCreated, contract.ToLedger(ledger))
}
