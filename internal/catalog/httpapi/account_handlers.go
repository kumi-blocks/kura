package httpapi

import (
	"net/http"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-labs/kumi-core/go/ids"
	"github.com/kumi-labs/kumi-core/go/page"

	"github.com/kumi-labs/core-kura/internal/catalog/command"
	"github.com/kumi-labs/core-kura/internal/catalog/contract"
	"github.com/kumi-labs/core-kura/internal/catalog/domain"
	"github.com/kumi-labs/core-kura/internal/catalog/query"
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

func (c *CatalogRoutes) getAccount(w http.ResponseWriter, r *http.Request) error {
	id, err := httpkit.ReadPathID(r, "account_id")
	if err != nil {
		return err
	}
	minVersion, err := httpkit.ReadMinVersion(r)
	if err != nil {
		return err
	}
	account, err := c.useCases.GetAccount.Execute(r.Context(), query.GetAccountInput{ID: id, MinVersion: minVersion})
	if err != nil {
		return err
	}
	return c.respond(r.Context(), w, http.StatusOK, contract.ToAccount(account))
}

func (c *CatalogRoutes) listAccounts(w http.ResponseWriter, r *http.Request) error {
	filter, err := readAccountFilter(r)
	if err != nil {
		return err
	}
	values := r.URL.Query()
	req, err := page.ParseQuery(values, page.Filters{
		"ledger_id": values.Get("ledger_id"), "external_id": values.Get("external_id"), "alias": values.Get("alias"),
		"holder_id": values.Get("holder_id"),
	})
	if err != nil {
		return err
	}
	result, err := c.useCases.ListAccounts.Execute(r.Context(), query.ListAccountsInput{Filter: filter, Request: req})
	if err != nil {
		return err
	}
	return c.respond(r.Context(), w, http.StatusOK, buildAccountList(result))
}

func (c *CatalogRoutes) listHolderAccounts(w http.ResponseWriter, r *http.Request) error {
	holderID, err := httpkit.ReadPathID(r, "holder_id")
	if err != nil {
		return err
	}
	req, err := page.ParseQuery(r.URL.Query(), page.Filters{"holder_id": holderID.String()})
	if err != nil {
		return err
	}
	result, err := c.useCases.ListHolderAccounts.Execute(r.Context(), query.ListHolderAccountsInput{HolderID: holderID, Request: req})
	if err != nil {
		return err
	}
	return c.respond(r.Context(), w, http.StatusOK, buildAccountList(result))
}

func buildAccountList(result page.Page[domain.Account]) ledgerrest.AccountList {
	list := ledgerrest.AccountList{Data: make([]ledgerrest.Account, 0, len(result.Items)), Page: contractkit.ToPage(result.Info())}
	for _, account := range result.Items {
		list.Data = append(list.Data, contract.ToAccount(account))
	}
	return list
}

func readOptionalID(id *ledgerrest.Id) *ids.UUID {
	if id == nil {
		return nil
	}
	converted := contractkit.FromID(*id)
	return &converted
}

func readAccountFilter(r *http.Request) (domain.AccountFilter, error) {
	var filter domain.AccountFilter
	var problems httpkit.FieldErrors
	values := r.URL.Query()
	if raw := values.Get("ledger_id"); raw != "" {
		id, err := ids.Parse(raw)
		if err != nil {
			problems.Add("ledger_id", "must be a UUID")
		}
		filter.LedgerID = &id
	}
	if values.Has("external_id") {
		externalID := values.Get("external_id")
		problems.CheckLength("external_id", externalID, 1, maxNameLength)
		filter.ExternalID = &externalID
	}
	if values.Has("alias") {
		alias := values.Get("alias")
		problems.CheckLength("alias", alias, 1, maxNameLength)
		filter.Alias = &alias
	}
	if raw := values.Get("holder_id"); raw != "" {
		id, err := ids.Parse(raw)
		if err != nil {
			problems.Add("holder_id", "must be a UUID")
		}
		filter.HolderID = &id
	}
	return filter, problems.ToError()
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
