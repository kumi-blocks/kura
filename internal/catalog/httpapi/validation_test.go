package httpapi

import (
	"testing"

	"github.com/kumi-labs/core-kura/internal/platform/httpkit"
)

func TestCheckTimezoneAcceptsIANANames(t *testing.T) {
	for _, name := range []string{"UTC", "America/Sao_Paulo", "America/New_York", "Asia/Kolkata", "Etc/GMT+3"} {
		var problems httpkit.FieldErrors
		checkTimezone(&problems, &name)
		if err := problems.ToError(); err != nil {
			t.Errorf("%s refused: %v", name, err)
		}
	}
	var problems httpkit.FieldErrors
	checkTimezone(&problems, nil)
	if err := problems.ToError(); err != nil {
		t.Errorf("absent timezone refused: %v", err)
	}
}

func TestCheckTimezoneRefusesUnknownNames(t *testing.T) {
	for _, name := range []string{"", "Local", "Mars/Olympus_Mons", "America/Sao Paulo", "../../etc/passwd", "-03:00", string(make([]byte, 65))} {
		var problems httpkit.FieldErrors
		checkTimezone(&problems, &name)
		if err := problems.ToError(); err == nil {
			t.Errorf("%q accepted", name)
		}
	}
}
