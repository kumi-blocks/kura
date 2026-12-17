package httpapi

import (
	"time"

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

// checkTimezone accepts an IANA time zone name known to the zone database; Local names the host's zone, not a zone.
func checkTimezone(problems *httpkit.FieldErrors, timezone *string) {
	if timezone == nil {
		return
	}
	if name := *timezone; name == "Local" {
		problems.Add("body.timezone", "must be an IANA time zone name, such as America/Sao_Paulo or UTC")
	} else if _, err := time.LoadLocation(name); err != nil {
		problems.Add("body.timezone", "must be an IANA time zone name, such as America/Sao_Paulo or UTC")
	}
}

func readOptionalString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func readMetadata(metadata *apitypes.Metadata) map[string]string {
	if metadata == nil {
		return nil
	}
	return *metadata
}
