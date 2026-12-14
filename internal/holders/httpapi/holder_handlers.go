package httpapi

import (
	"net/http"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"

	"github.com/kumi-labs/core-kura/internal/holders/command"
	"github.com/kumi-labs/core-kura/internal/holders/contract"
	"github.com/kumi-labs/core-kura/internal/holders/domain"
	"github.com/kumi-labs/core-kura/internal/platform/httpkit"
)

func (h *HolderRoutes) createHolder(w http.ResponseWriter, r *http.Request) error {
	if err := httpkit.CheckIdempotencyKey(r); err != nil {
		return err
	}
	var body ledgerrest.CreateHolderRequest
	if err := httpkit.DecodeBody(w, r, &body, "document", "type", "name"); err != nil {
		return err
	}
	var problems httpkit.FieldErrors
	var document domain.Document
	if body.Type.Valid() {
		parsed, err := domain.ParseDocument(body.Document, domain.HolderType(body.Type))
		if err != nil {
			problems.Add("document", err.Error())
		}
		document = parsed
	} else {
		problems.Add("type", "must be individual or company")
	}
	problems.CheckLength("name", body.Name, 1, maxNameLength)
	problems.CheckMetadata(body.Metadata)
	if err := problems.ToError(); err != nil {
		return err
	}
	holder, err := h.useCases.CreateHolder.Execute(r.Context(), command.CreateHolderInput{
		Document: document, Type: domain.HolderType(body.Type), Name: body.Name, Metadata: httpkit.ReadMetadata(body.Metadata),
	})
	if err != nil {
		return err
	}
	return h.respond(r.Context(), w, http.StatusCreated, contract.ToHolder(holder))
}

func (h *HolderRoutes) updateHolder(w http.ResponseWriter, r *http.Request) error {
	id, err := httpkit.ReadPathID(r, "holder_id")
	if err != nil {
		return err
	}
	if err = httpkit.CheckIdempotencyKey(r); err != nil {
		return err
	}
	var body ledgerrest.UpdateHolderRequest
	if err = httpkit.DecodeBody(w, r, &body); err != nil {
		return err
	}
	var problems httpkit.FieldErrors
	if body.Name == nil && body.Status == nil && body.Metadata == nil {
		problems.Add("", "at least one of name, status or metadata is required")
	}
	problems.CheckOptionalLength("name", body.Name, 1, maxNameLength)
	if body.Status != nil && !body.Status.Valid() {
		problems.Add("status", "must be active or inactive")
	}
	problems.CheckMetadata(body.Metadata)
	if err = problems.ToError(); err != nil {
		return err
	}
	changes := domain.HolderChanges{Name: body.Name, Metadata: httpkit.ReadMetadata(body.Metadata)}
	if body.Status != nil {
		status := domain.HolderStatus(*body.Status)
		changes.Status = &status
	}
	holder, err := h.useCases.UpdateHolder.Execute(r.Context(), command.UpdateHolderInput{HolderID: id, Changes: changes})
	if err != nil {
		return err
	}
	return h.respond(r.Context(), w, http.StatusOK, contract.ToHolder(holder))
}
