package httpapi

import (
	"net/http"
	"regexp"

	"github.com/kumi-labs/kumi-core/go/errs"

	"github.com/kumi-labs/core-kura/internal/platform/httpkit"
)

const maxNameLength = 255

var overdraftLimitPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)$`)

func readPathAssetCode(r *http.Request) (string, error) {
	var problems httpkit.FieldErrors
	code := r.PathValue("asset")
	problems.CheckPattern("asset", code, httpkit.AssetCodePattern)
	return code, problems.ToError()
}

func isProjectionBehind(err error) bool {
	return errs.HasCode(err, errs.Conflict)
}
