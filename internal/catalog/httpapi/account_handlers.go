package httpapi

import (
	"net/http"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-labs/kumi-core/go/ids"

	"github.com/kumi-labs/core-kura/internal/catalog/command"
	"github.com/kumi-labs/core-kura/internal/catalog/contract"
	"github.com/kumi-labs/core-kura/internal/catalog/domain"
	"github.com/kumi-labs/core-kura/internal/platform/contractkit"

	"github.com/kumi-labs/core-kura/internal/platform/httpkit"
)

func (c *CatalogRoutes) createAccount(w http.ResponseWriter, r *http.Request) error {
	if err := httpkit.CheckIdempotencyKey(r); err != nil {
		return err
	}
	var body ledgerrest.CreateAccountRequest
	if err := httpkit.DecodeBody(w, r, &body, "ledger_id", "alias", "name"); err != nil {
		return err
	}
	var problems httpkit.FieldErrors
	problems.CheckLength("alias", body.Alias, 1, maxNameLength)
	problems.CheckLength("name", body.Name, 1, maxNameLength)
	problems.CheckOptionalLength("external_id", body.ExternalId, 1, maxNameLength)
	if body.NormalSide != nil && !body.NormalSide.Valid() {
		problems.Add("normal_side", "must be debit or credit")
	}
	problems.CheckMetadata(body.Metadata)
	if err := problems.ToError(); err != nil {
		return err
	}
	in := command.CreateAccountInput{
		LedgerID: contractkit.FromID(body.LedgerId), HolderID: readOptionalID(body.HolderId), ExternalID: body.ExternalId,
		Alias: body.Alias, Name: body.Name, Metadata: httpkit.ReadMetadata(body.Metadata),
	}
	if body.NormalSide != nil {
		in.NormalSide = domain.NormalSide(*body.NormalSide)
	}
	if body.AllowOverdraft != nil {
		in.AllowOverdraft = *body.AllowOverdraft
	}
	account, err := c.useCases.CreateAccount.Execute(r.Context(), in)
	if err != nil {
		return err
	}
	return c.respond(r.Context(), w, http.StatusCreated, contract.ToAccount(account))
}

func readOptionalID(id *ledgerrest.Id) *ids.UUID {
	if id == nil {
		return nil
	}
	converted := contractkit.FromID(*id)
	return &converted
}

func (c *CatalogRoutes) updateAccount(w http.ResponseWriter, r *http.Request) error {
	id, err := httpkit.ReadPathID(r, "account_id")
	if err != nil {
		return err
	}
	if err = httpkit.CheckIdempotencyKey(r); err != nil {
		return err
	}
	var body ledgerrest.UpdateAccountRequest
	if err = httpkit.DecodeBody(w, r, &body); err != nil {
		return err
	}
	var problems httpkit.FieldErrors
	if body.Name == nil && body.Status == nil && body.HolderId == nil && body.Metadata == nil {
		problems.Add("", "at least one of name, status, holder_id or metadata is required")
	}
	problems.CheckOptionalLength("name", body.Name, 1, maxNameLength)
	if body.Status != nil && !body.Status.Valid() {
		problems.Add("status", "must be active, blocked or closed")
	}
	problems.CheckMetadata(body.Metadata)
	if err = problems.ToError(); err != nil {
		return err
	}
	changes := domain.AccountChanges{Name: body.Name, HolderID: readOptionalID(body.HolderId), Metadata: httpkit.ReadMetadata(body.Metadata)}
	if body.Status != nil {
		status := domain.AccountStatus(*body.Status)
		changes.Status = &status
	}
	account, err := c.useCases.UpdateAccount.Execute(r.Context(), command.UpdateAccountInput{AccountID: id, Changes: changes})
	if err != nil {
		return err
	}
	return c.respond(r.Context(), w, http.StatusOK, contract.ToAccount(account))
}
