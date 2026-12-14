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

const maxAssetScale = 18

func (c *CatalogRoutes) createAsset(w http.ResponseWriter, r *http.Request) error {
	if err := httpkit.CheckIdempotencyKey(r); err != nil {
		return err
	}
	var body ledgerrest.CreateAssetRequest
	if err := httpkit.DecodeBody(w, r, &body, "code", "name", "scale"); err != nil {
		return err
	}
	var problems httpkit.FieldErrors
	problems.CheckPattern("code", body.Code, httpkit.AssetCodePattern)
	problems.CheckLength("name", body.Name, 1, maxNameLength)
	if body.Scale < 0 || body.Scale > maxAssetScale {
		problems.Add("scale", "must be between 0 and 18")
	}
	problems.CheckMetadata(body.Metadata)
	if err := problems.ToError(); err != nil {
		return err
	}
	asset, err := c.useCases.CreateAsset.Execute(r.Context(), command.CreateAssetInput{
		Code: body.Code, Name: body.Name, Scale: body.Scale, Metadata: httpkit.ReadMetadata(body.Metadata),
	})
	if err != nil {
		return err
	}
	return c.respond(r.Context(), w, http.StatusCreated, contract.ToAsset(asset))
}

func (c *CatalogRoutes) getAsset(w http.ResponseWriter, r *http.Request) error {
	code, err := readPathAssetCode(r)
	if err != nil {
		return err
	}
	minVersion, err := httpkit.ReadMinVersion(r)
	if err != nil {
		return err
	}
	asset, err := c.useCases.GetAsset.Execute(r.Context(), query.GetAssetInput{Code: code, MinVersion: minVersion})
	if err != nil {
		return err
	}
	return c.respond(r.Context(), w, http.StatusOK, contract.ToAsset(asset))
}

func (c *CatalogRoutes) listAssets(w http.ResponseWriter, r *http.Request) error {
	req, err := page.ParseQuery(r.URL.Query(), nil)
	if err != nil {
		return err
	}
	result, err := c.useCases.ListAssets.Execute(r.Context(), req)
	if err != nil {
		return err
	}
	list := ledgerrest.AssetList{Data: make([]ledgerrest.Asset, 0, len(result.Items)), Page: contractkit.ToPage(result.Info())}
	for _, asset := range result.Items {
		list.Data = append(list.Data, contract.ToAsset(asset))
	}
	return c.respond(r.Context(), w, http.StatusOK, list)
}
