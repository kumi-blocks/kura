package httpkit

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/page"
)

const retryAfterSeconds = 1

// FieldErrors collects the rules the schema cannot express. A field is named where it is, as huma names the
// fields it validates: body.legs[0].amount, query.limit, path.account_id.
type FieldErrors []errs.FieldError

func (f *FieldErrors) Add(field, message string) {
	*f = append(*f, errs.FieldError{Field: field, Code: errs.InvalidField.Code, Message: message})
}

func (f FieldErrors) ToError() error {
	if len(f) == 0 {
		return nil
	}
	return errs.New(errs.ValidationFailed, "the request has invalid fields").WithFields(f...)
}

// PageQuery is the limit and cursor of a list.
type PageQuery struct {
	Limit  int32  `query:"limit" minimum:"1" maximum:"200" default:"50"`
	Cursor string "query:\"cursor\" doc:\"Opaque value of `page.next_cursor`. Only valid with the same filters.\""
}

func (q PageQuery) ParsePage(filters page.Filters) (page.Request, error) {
	return page.ParseRequest(strconv.Itoa(int(q.Limit)), q.Cursor, filters)
}

// ToRetryable tells the client when to read again after a projection that has not reached min_version.
func ToRetryable(err error) error {
	if errs.HasCode(err, errs.Conflict) {
		return huma.ErrorWithHeaders(err, http.Header{"Retry-After": {strconv.Itoa(retryAfterSeconds)}})
	}
	return err
}

// refuseBlankQueryValues keeps the rule of the contract: a query parameter is absent or has a value, and a blank
// one never means "no filter".
func refuseBlankQueryValues(api huma.API) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		u := ctx.URL()
		values := u.Query()
		names := make([]string, 0, len(values))
		for name := range values {
			names = append(names, name)
		}
		slices.Sort(names)
		var problems FieldErrors
		for _, name := range names {
			if slices.ContainsFunc(values[name], isBlank) {
				problems.Add("query."+name, "must not be empty when present")
			}
		}
		if err := problems.ToError(); err != nil {
			_ = huma.WriteErr(api, ctx, http.StatusBadRequest, "", err)
			return
		}
		next(ctx)
	}
}

func isBlank(value string) bool {
	return strings.TrimSpace(value) == ""
}

// addRetryAfter documents the Retry-After of the 409 a query answers while the projection is behind min_version.
func addRetryAfter(oapi *huma.OpenAPI) {
	oapi.OnAddOperation = append(oapi.OnAddOperation, func(_ *huma.OpenAPI, op *huma.Operation) {
		conflict, ok := op.Responses[strconv.Itoa(http.StatusConflict)]
		if !ok || op.Method != http.MethodGet {
			return
		}
		if conflict.Headers == nil {
			conflict.Headers = map[string]*huma.Param{}
		}
		conflict.Headers["Retry-After"] = &huma.Param{
			Description: "Seconds to wait before reading again.",
			Schema:      &huma.Schema{Type: huma.TypeInteger},
		}
	})
}

// addMoneyChallenge documents the WWW-Authenticate of the 401 an operation that moves money answers (ADR 16).
func addMoneyChallenge(oapi *huma.OpenAPI) {
	oapi.OnAddOperation = append(oapi.OnAddOperation, func(_ *huma.OpenAPI, op *huma.Operation) {
		if len(op.Security) == 1 && op.Security[0][DPoPScheme] != nil {
			documentMoneyRefusal(op)
		}
	})
}

func documentMoneyRefusal(op *huma.Operation) {
	response, ok := op.Responses[strconv.Itoa(http.StatusUnauthorized)]
	if !ok {
		return
	}
	if response.Headers == nil {
		response.Headers = map[string]*huma.Param{}
	}
	response.Headers["WWW-Authenticate"] = &huma.Param{
		Description: "`DPoP error=\"invalid_token\"` when the token is not bound to a key or is sent as `Bearer`; `DPoP error=\"invalid_dpop_proof\"` when the `DPoP` proof is missing, signed for another method, URL or origin, or replayed; `DPoP error=\"insufficient_user_authentication\"` (RFC 9470) when a token issued to a person has no `mfa` in `amr`.",
		Schema:      &huma.Schema{Type: huma.TypeString},
	}
}
