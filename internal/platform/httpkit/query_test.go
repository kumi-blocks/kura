package httpkit

import (
	"net/url"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
)

func TestCheckQueryValuesAcceptsAbsentAndFilledParameters(t *testing.T) {
	for _, raw := range []string{"", "holder_id=0193a8f2-7c1e-7000-8000-000000000001", "alias=main&limit=2"} {
		values, _ := url.ParseQuery(raw)
		if err := CheckQueryValues(values); err != nil {
			t.Errorf("%q: err = %v", raw, err)
		}
	}
}

func TestCheckQueryValuesRejectsEachPresentEmptyParameter(t *testing.T) {
	cases := map[string][]string{
		"holder_id=":                        {"holder_id"},
		"holder_id":                         {"holder_id"},
		"alias=%20%20":                      {"alias"},
		"status=active&status=":             {"status"},
		"ledger_id=&balance_key=&asset=BRL": {"balance_key", "ledger_id"},
		"cursor=&limit=":                    {"cursor", "limit"},
	}
	for raw, fields := range cases {
		values, _ := url.ParseQuery(raw)
		e, ok := errs.As(CheckQueryValues(values))
		if !ok || e.Code() != errs.ValidationFailed.Code || len(e.Fields()) != len(fields) {
			t.Errorf("%q: err = %v", raw, e)
			continue
		}
		for i, field := range e.Fields() {
			if field.Field != fields[i] || field.Code != errs.InvalidField.Code {
				t.Errorf("%q: field %d = %+v", raw, i, field)
			}
		}
	}
}
