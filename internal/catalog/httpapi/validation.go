package httpapi

import (
	"net/http"
	"regexp"
	"time"

	"github.com/kumi-labs/core-kura/internal/platform/httpkit"
)

const (
	maxNameLength     = 255
	maxTimezoneLength = 64
)

var overdraftLimitPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)$`)

func readPathAssetCode(r *http.Request) (string, error) {
	var problems httpkit.FieldErrors
	code := r.PathValue("asset")
	problems.CheckPattern("asset", code, httpkit.AssetCodePattern)
	return code, problems.ToError()
}

// checkTimezone accepts an IANA time zone name known to the zone database; Local names the host's zone, not a zone.
func checkTimezone(problems *httpkit.FieldErrors, timezone *string) {
	if timezone == nil {
		return
	}
	name := *timezone
	if name == "" || len(name) > maxTimezoneLength || name == "Local" {
		problems.Add("timezone", "must be an IANA time zone name, such as America/Sao_Paulo or UTC")
		return
	}
	if _, err := time.LoadLocation(name); err != nil {
		problems.Add("timezone", "must be an IANA time zone name, such as America/Sao_Paulo or UTC")
	}
}

func readOptionalString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
