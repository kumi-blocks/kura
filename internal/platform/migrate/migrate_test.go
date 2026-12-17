package migrate

import (
	"log/slog"
	"strings"
	"testing"
	"testing/fstest"
)

func TestValidateSchema(t *testing.T) {
	for _, accepted := range []string{"kura", "kura_test_1", strings.Repeat("a", 55)} {
		if err := ValidateSchema(accepted); err != nil {
			t.Errorf("want %q accepted, got %v", accepted, err)
		}
	}
	for _, rejected := range []string{"", "public", "pg_catalog", "Kura", `a"; drop`, strings.Repeat("a", 56)} {
		if err := ValidateSchema(rejected); err == nil {
			t.Errorf("want %q rejected", rejected)
		}
	}
}

func TestNewRejectsInvalidOptions(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	source := fstest.MapFS{}
	for name, opts := range map[string]Options{
		"no schema":    {DatabaseURL: "postgres://localhost/db", Source: source},
		"no source":    {DatabaseURL: "postgres://localhost/db", Schema: "kura"},
		"bad database": {DatabaseURL: "postgres://localhost:notaport/db", Source: source, Schema: "kura"},
	} {
		if _, err := New(logger, opts); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if _, err := New(logger, Options{DatabaseURL: "host=localhost dbname=db", Source: source, Schema: "kura"}); err != nil {
		t.Errorf("want keyword/value dsn accepted, got %v", err)
	}
}

func TestBuildSchemaName(t *testing.T) {
	if got := BuildSchemaName("kura", "ledger"); got != "kura_ledger" {
		t.Errorf("got %s", got)
	}
}
