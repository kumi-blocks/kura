package httpkit

import (
	_ "embed"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-openapi/go/apierr"

	"github.com/kumi-blocks/kura/internal/errcodes"
)

const (
	SecurityScheme = "bearerAuth"
	DPoPScheme     = "dpopAuth"
	RoutePrefix    = "/kura/v1"
	Title          = "Kumi Kura Ledger API"

	SurfaceWrite = "write"
	SurfaceQuery = "query"
	surfaceKey   = "x-kumi-surface"
	auditKey     = "x-kumi-audit"
)

const (
	ScopeLedgersRead         auth.Permission = "kura:ledgers:read"
	ScopeLedgersWrite        auth.Permission = "kura:ledgers:write"
	ScopeAssetsRead          auth.Permission = "kura:assets:read"
	ScopeAssetsWrite         auth.Permission = "kura:assets:write"
	ScopeAccountsRead        auth.Permission = "kura:accounts:read"
	ScopeAccountsWrite       auth.Permission = "kura:accounts:write"
	ScopeBalancesRead        auth.Permission = "kura:balances:read"
	ScopeLimitsWrite         auth.Permission = "kura:limits:write"
	ScopeStatementsRead      auth.Permission = "kura:statements:read"
	ScopeTransactionsRead    auth.Permission = "kura:transactions:read"
	ScopeTransactionsWrite   auth.Permission = "kura:transactions:write"
	ScopeTransactionsReverse auth.Permission = "kura:transactions:reverse"
	ScopeHoldsRead           auth.Permission = "kura:holds:read"
	ScopeHoldsWrite          auth.Permission = "kura:holds:write"
	ScopeHoldersRead         auth.Permission = "kura:holders:read"
	ScopeHoldersWrite        auth.Permission = "kura:holders:write"
	ScopeRoutesRead          auth.Permission = "kura:routes:read"
	ScopeRoutesWrite         auth.Permission = "kura:routes:write"
	ScopeFeesRead            auth.Permission = "kura:fees:read"
	ScopeFeesWrite           auth.Permission = "kura:fees:write"
	ScopeLicenseRead         auth.Permission = "kura:license:read"
)

//go:embed description.md
var apiDescription string

// Registrar puts the operations of one module on the API.
type Registrar interface {
	Register(api huma.API)
}

// NewConfig turns off the docs, spec and schema routes of huma (kumi-openapi apidocs serves them) and the $schema
// link in bodies. The routes keep the /kura prefix, so the server is the edge host alone (ADR 12).
func NewConfig() huma.Config {
	config := huma.DefaultConfig(Title, "1.0.0")
	config.Info.Description = strings.TrimSpace(apiDescription)
	config.Info.License = &huma.License{Name: "Proprietary", Identifier: "LicenseRef-Proprietary"}
	config.Servers = []*huma.Server{{URL: "https://api.kumi.dev", Description: "Edge"}}
	config.Components.SecuritySchemes = map[string]*huma.SecurityScheme{
		SecurityScheme: {Type: "http", Scheme: "bearer", BearerFormat: "JWT", Description: "The `tid` claim selects the tenant."},
		DPoPScheme:     {Type: "http", Scheme: "DPoP", Description: "A token bound to the client key (RFC 9449), sent as `Authorization: DPoP <token>` with a `DPoP` proof for the method and URL of each request. The operations that move money take only this scheme, and a token issued to a person must also carry `mfa` in its `amr` claim. The `tid` claim selects the tenant."},
	}
	for _, tag := range []string{"ledgers", "assets", "accounts", "transactions", "holds", "balances", "holders", "routes", "fees", "closes", "license"} {
		config.Tags = append(config.Tags, &huma.Tag{Name: tag})
	}
	config.Extensions = map[string]any{scopesKey: ReadScopeBlock()}
	config.DocsPath = ""
	config.OpenAPIPath = ""
	config.SchemasPath = ""
	config.CreateHooks = nil
	return config
}

// NewAPI registers the operations of routes on mux. Arrays are not nullable: a nil slice is never answered and a
// null array in a request is refused, as in the contract before huma. A query parameter sent blank is refused
// before any operation runs.
func NewAPI(mux humago.Mux, routes ...Registrar) huma.API {
	huma.DefaultArrayNullable = false
	api := humago.New(mux, NewConfig())
	apierr.Install(api, errcodes.ListCatalog(), apierr.WithChain(ListChainErrors()...), apierr.WithRateLimitHeaders())
	addRetryAfter(api.OpenAPI())
	addChallenges(api.OpenAPI())
	copySuccessResponse(api.OpenAPI())
	requireHeaderValues(api.OpenAPI())
	api.UseMiddleware(refuseBlankQueryValues(api))
	for _, r := range routes {
		r.Register(api)
	}
	return api
}

// ListChainErrors are the codes any route can answer before its handler: those of every service and the usage limit
// the tenant gate refuses with.
func ListChainErrors() []errs.Definition {
	return append(apierr.DefaultChain(), errs.UsageLimitReached)
}

// copySuccessResponse gives a second success status (putFeePackage answers 200 and 201) the schema and the headers of
// the first.
func copySuccessResponse(oapi *huma.OpenAPI) {
	oapi.OnAddOperation = append(oapi.OnAddOperation, func(_ *huma.OpenAPI, op *huma.Operation) {
		first := op.Responses[strconv.Itoa(op.DefaultStatus)]
		if first == nil || first.Content[jsonContentType] == nil {
			return
		}
		for code, response := range op.Responses {
			media := response.Content[jsonContentType]
			if !strings.HasPrefix(code, "2") || media == nil || media.Schema != nil {
				continue
			}
			media.Schema = first.Content[jsonContentType].Schema
			if response.Headers == nil {
				response.Headers = map[string]*huma.Param{}
			}
			for name, header := range first.Headers {
				if _, ok := response.Headers[name]; !ok {
					response.Headers[name] = header
				}
			}
		}
	})
}

// requireHeaderValues documents a response header as its type alone: an optional header is absent, never null.
func requireHeaderValues(oapi *huma.OpenAPI) {
	oapi.OnAddOperation = append(oapi.OnAddOperation, func(_ *huma.OpenAPI, op *huma.Operation) {
		for _, response := range op.Responses {
			for _, header := range response.Headers {
				if header.Schema != nil {
					header.Schema.Nullable = false
				}
			}
		}
	})
}
