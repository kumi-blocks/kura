// Package apitypes holds the request and response bodies of the Kura API. The huma tags on them are the contract:
// the OpenAPI document is generated from these types and the requests are validated against it.
package apitypes

import (
	"encoding/json"
	"reflect"
	"time"

	"github.com/danielgtaylor/huma/v2"
)

const (
	maxAccountParams       = 100
	maxMetadataEntries     = 50
	maxMetadataValueLength = 500
	dateLayout             = "2006-01-02"
)

type Metadata map[string]string

func (Metadata) Schema(huma.Registry) *huma.Schema {
	return &huma.Schema{
		Type:                 huma.TypeObject,
		MaxProperties:        ptr(maxMetadataEntries),
		AdditionalProperties: &huma.Schema{Type: huma.TypeString, MaxLength: ptr(maxMetadataValueLength)},
	}
}

// AccountsByParam names the account of each account parameter of a route.
type AccountsByParam map[string]ID

func (AccountsByParam) Schema(huma.Registry) *huma.Schema {
	return &huma.Schema{
		Type:                 huma.TypeObject,
		MaxProperties:        ptr(maxAccountParams),
		AdditionalProperties: &huma.Schema{Type: huma.TypeString, Format: "uuid"},
	}
}

// Date is a calendar day, YYYY-MM-DD.
type Date struct {
	time.Time
}

func (Date) Schema(huma.Registry) *huma.Schema {
	return &huma.Schema{Type: huma.TypeString, Format: "date"}
}

func (d Date) String() string {
	return d.Format(dateLayout)
}

func (d Date) MarshalText() ([]byte, error) {
	return []byte(d.Format(dateLayout)), nil
}

func (d *Date) UnmarshalText(text []byte) error {
	parsed, err := time.Parse(dateLayout, string(text))
	if err != nil {
		return err
	}
	d.Time = parsed
	return nil
}

func (d Date) MarshalJSON() ([]byte, error) {
	return json.Marshal(d.Format(dateLayout))
}

func (d *Date) UnmarshalJSON(data []byte) error {
	var text string
	if err := json.Unmarshal(data, &text); err != nil {
		return err
	}
	return d.UnmarshalText([]byte(text))
}

// Stored is a body the read model keeps already encoded as T: it is answered as is, and documented as T.
type Stored[T any] json.RawMessage

func (Stored[T]) Schema(r huma.Registry) *huma.Schema {
	return r.Schema(reflect.TypeFor[T](), true, "")
}

func (s Stored[T]) MarshalJSON() ([]byte, error) {
	return s, nil
}

type RouteAmountSource string

func (RouteAmountSource) Schema(huma.Registry) *huma.Schema {
	return &huma.Schema{Type: huma.TypeString, Enum: []any{"amount", "fixed", "share"}}
}

func ptr[T any](v T) *T {
	return &v
}
