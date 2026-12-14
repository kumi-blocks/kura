package httpapi

import (
	"net/http"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-labs/kumi-core/go/page"

	"github.com/kumi-labs/core-kura/internal/holders/command"
	"github.com/kumi-labs/core-kura/internal/holders/contract"
	"github.com/kumi-labs/core-kura/internal/holders/domain"
	"github.com/kumi-labs/core-kura/internal/holders/query"
	"github.com/kumi-labs/core-kura/internal/platform/contractkit"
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

func (h *HolderRoutes) getHolder(w http.ResponseWriter, r *http.Request) error {
	id, err := httpkit.ReadPathID(r, "holder_id")
	if err != nil {
		return err
	}
	minVersion, err := httpkit.ReadMinVersion(r)
	if err != nil {
		return err
	}
	holder, err := h.useCases.GetHolder.Execute(r.Context(), query.GetHolderInput{ID: id, MinVersion: minVersion})
	if err != nil {
		return err
	}
	return h.respond(r.Context(), w, http.StatusOK, contract.ToHolder(holder))
}

func (h *HolderRoutes) listHolders(w http.ResponseWriter, r *http.Request) error {
	filter, err := readHolderFilter(r)
	if err != nil {
		return err
	}
	values := r.URL.Query()
	req, err := page.ParseQuery(values, page.Filters{"type": values.Get("type"), "status": values.Get("status")})
	if err != nil {
		return err
	}
	result, err := h.useCases.ListHolders.Execute(r.Context(), query.ListHoldersInput{Filter: filter, Request: req})
	if err != nil {
		return err
	}
	list := ledgerrest.HolderList{Data: make([]ledgerrest.Holder, 0, len(result.Items)), Page: contractkit.ToPage(result.Info())}
	for _, holder := range result.Items {
		list.Data = append(list.Data, contract.ToHolder(holder))
	}
	return h.respond(r.Context(), w, http.StatusOK, list)
}

func readHolderFilter(r *http.Request) (domain.HolderFilter, error) {
	var filter domain.HolderFilter
	var problems httpkit.FieldErrors
	values := r.URL.Query()
	if values.Has("type") {
		holderType := ledgerrest.HolderType(values.Get("type"))
		if !holderType.Valid() {
			problems.Add("type", "must be individual or company")
		}
		converted := domain.HolderType(holderType)
		filter.Type = &converted
	}
	if values.Has("status") {
		status := ledgerrest.HolderStatus(values.Get("status"))
		if !status.Valid() {
			problems.Add("status", "must be active or inactive")
		}
		converted := domain.HolderStatus(status)
		filter.Status = &converted
	}
	return filter, problems.ToError()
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
