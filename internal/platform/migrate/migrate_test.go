package migrate

import (
	"log/slog"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

func TestValidateBaseSchemas(t *testing.T) {
	if err := validateBaseSchemas([]string{"tenant_a", "tenant_b"}); err != nil {
		t.Errorf("want tenant schemas accepted, got %v", err)
	}
	for _, rejected := range [][]string{{"public"}, {"pg_catalog"}, {`a"; drop`}, {strings.Repeat("a", 56)}} {
		if err := validateBaseSchemas(rejected); err == nil {
			t.Errorf("want %v rejected", rejected)
		}
	}
}

func TestNewRejectsInvalidOptions(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	source := fstest.MapFS{}
	for name, opts := range map[string]Options{
		"no schema":    {DatabaseURL: "postgres://localhost/db", Source: source},
		"no source":    {DatabaseURL: "postgres://localhost/db", BaseSchemas: []string{"tenant_a"}},
		"bad database": {DatabaseURL: "postgres://localhost:notaport/db", Source: source, BaseSchemas: []string{"tenant_a"}},
	} {
		if _, err := New(logger, opts); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if _, err := New(logger, Options{DatabaseURL: "host=localhost dbname=db", Source: source, BaseSchemas: []string{"tenant_a"}}); err != nil {
		t.Errorf("want keyword/value dsn accepted, got %v", err)
	}
	if _, err := New(logger, Options{DatabaseURL: "postgres://localhost/db", Source: source, IncludeProvisioned: true}); err != nil {
		t.Errorf("want only provisioned tenants accepted, got %v", err)
	}
}

func TestListBaseSchemas(t *testing.T) {
	shared, err := ListBaseSchemas(tenancy.Config{
		Mode:    tenancy.ModeShared,
		Tenants: "01990000-0000-7000-8000-00000000000a=tenant_a,01990000-0000-7000-8000-00000000000b=tenant_b",
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(shared, ",") != "tenant_a,tenant_b" {
		t.Errorf("want both tenants in order, got %v", shared)
	}
	single, err := ListBaseSchemas(tenancy.Config{Mode: tenancy.ModeSingle, TenantID: "01990000-0000-7000-8000-0000000000ff", Schema: "kura"})
	if err != nil {
		t.Fatal(err)
	}
	if len(single) != 1 || single[0] != "kura" {
		t.Errorf("want [kura], got %v", single)
	}
	if _, err := ListBaseSchemas(tenancy.Config{Mode: tenancy.ModeShared}); err == nil {
		t.Error("want shared mode without tenants rejected")
	}
	if hashira, err := ListBaseSchemas(tenancy.Config{Mode: tenancy.ModeShared, Source: tenancy.SourceHashira}); err != nil || len(hashira) != 0 {
		t.Errorf("want no static base and no error with Hashira tenants, got %v %v", hashira, err)
	}
}

func TestBuildSchemaName(t *testing.T) {
	if got := BuildSchemaName("tenant_a", "ledger"); got != "tenant_a_ledger" {
		t.Errorf("got %s", got)
	}
}
