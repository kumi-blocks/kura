package httpapi

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

var getLicenseOperation = httpkit.Operation{
	ID:          "getLicense",
	Method:      http.MethodGet,
	Path:        "/license",
	Tags:        []string{"license"},
	Scope:       httpkit.ScopeLicenseRead,
	Status:      http.StatusOK,
	Summary:     "Get the license of this installation",
	Description: "What the license installed next to Kura covers and until when, never its token. An expired license\nrefuses the administrative operations (`KUMI-0017`) and never the money ones. Where Kumi runs Kura\nthe license is Kumi's, and the answer is `404`.",
	Response:    "The installed license",
	Errors:      []errs.Definition{errs.NotFound},
}

type licenseOutput struct {
	Body apitypes.License
}

func (l *LicenseRoutes) Register(api huma.API) {
	httpkit.Register(api, l.logger, getLicenseOperation, l.getLicense)
}
