package httpkit

import (
	"net/http"
	"regexp"
	"strconv"
	"unicode/utf8"

	ledgerrest "github.com/kumi-blocks/kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

const (
	maxMetadataEntries     = 50
	maxMetadataValueLength = 500
	maxIdempotencyKey      = 255
)

var (
	AssetCodePattern  = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,15}$`)
	BalanceKeyPattern = regexp.MustCompile(`^[a-z0-9_.-]{1,64}$`)
	RouteCodePattern  = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)
)

func (f *FieldErrors) CheckLength(field, value string, minLength, maxLength int) {
	if n := utf8.RuneCountInString(value); n < minLength || n > maxLength {
		f.Add(field, "must have between "+strconv.Itoa(minLength)+" and "+strconv.Itoa(maxLength)+" characters")
	}
}

func (f *FieldErrors) CheckOptionalLength(field string, value *string, minLength, maxLength int) {
	if value != nil {
		f.CheckLength(field, *value, minLength, maxLength)
	}
}

func (f *FieldErrors) CheckPattern(field, value string, pattern *regexp.Regexp) {
	if !pattern.MatchString(value) {
		f.Add(field, "must match "+pattern.String())
	}
}

func (f *FieldErrors) CheckMetadata(metadata *ledgerrest.Metadata) {
	if metadata == nil {
		return
	}
	if len(*metadata) > maxMetadataEntries {
		f.Add("metadata", "must have at most 50 entries")
	}
	for key, value := range *metadata {
		if utf8.RuneCountInString(value) > maxMetadataValueLength {
			f.Add("metadata."+key, "must have at most 500 characters")
		}
	}
}

func ReadMetadata(metadata *ledgerrest.Metadata) map[string]string {
	if metadata == nil {
		return nil
	}
	return *metadata
}

func ReadPathID(r *http.Request, name string) (ids.UUID, error) {
	id, err := ids.Parse(r.PathValue(name))
	if err != nil {
		var problems FieldErrors
		problems.Add(name, "must be a UUID")
		return ids.Nil, problems.ToError()
	}
	return id, nil
}

func ReadMinVersion(r *http.Request) (*int64, error) {
	raw := r.URL.Query().Get("min_version")
	if raw == "" {
		return nil, nil
	}
	version, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || version < 1 {
		var problems FieldErrors
		problems.Add("min_version", "must be an integer greater than zero")
		return nil, problems.ToError()
	}
	return &version, nil
}

func CheckIdempotencyKey(r *http.Request) error {
	values, ok := r.Header[http.CanonicalHeaderKey("Idempotency-Key")]
	if !ok {
		return nil
	}
	if len(values) != 1 || len(values[0]) < 1 || len(values[0]) > maxIdempotencyKey {
		var problems FieldErrors
		problems.Add("Idempotency-Key", "must have between 1 and 255 characters")
		return problems.ToError()
	}
	return nil
}
