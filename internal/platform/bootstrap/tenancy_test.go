package bootstrap

import (
	"context"
	"log/slog"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/hashira"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

const staticTenant = "01990000-0000-7000-8000-00000000000a"

func newHashiraConfig(static string) Config {
	return Config{
		KafkaBrokers: []string{"localhost:9092"},
		Tenancy:      tenancy.Config{Source: tenancy.SourceHashira, Mode: tenancy.ModeShared, Tenants: static},
		Hashira:      hashira.Config{URL: "http://127.0.0.1:1", Token: hashira.TokenConfig{URL: "http://127.0.0.1:1/oauth2/token"}},
	}
}

func TestBuildResolverPicksTheSource(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	static, err := buildResolver(Config{Tenancy: tenancy.Config{Mode: tenancy.ModeShared, Tenants: staticTenant + "=tenant_acme"}}, logger)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := static.(*tenancy.StaticResolver); !ok {
		t.Fatalf("resolver = %T, want static", static)
	}
	remote, err := buildResolver(newHashiraConfig(""), logger)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := remote.(*hashira.Resolver); !ok {
		t.Fatalf("resolver = %T, want hashira", remote)
	}
	if _, err := buildResolver(Config{Tenancy: tenancy.Config{Source: tenancy.SourceHashira, Mode: tenancy.ModeSingle}}, logger); err == nil {
		t.Fatal("hashira with single mode must be refused")
	}
	if _, err := buildResolver(Config{Tenancy: tenancy.Config{Source: tenancy.SourceHashira, Mode: tenancy.ModeShared}}, logger); err == nil {
		t.Fatal("hashira without a url must be refused")
	}
}

func TestLayeredResolverServesStaticTenantsLocally(t *testing.T) {
	resolver, err := buildResolver(newHashiraConfig(staticTenant+"=tenant_acme"), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	layered, ok := resolver.(*layeredResolver)
	if !ok {
		t.Fatalf("resolver = %T, want layered", resolver)
	}
	id, _ := ids.Parse(staticTenant)
	got, err := layered.Resolve(context.Background(), id)
	if err != nil || got.Resources.Schema != "tenant_acme" {
		t.Fatalf("tenant = %+v err = %v", got, err)
	}
	if _, err := layered.Resolve(context.Background(), ids.NewV7()); !errs.HasCode(err, errs.Unavailable) {
		t.Fatalf("an unknown tenant must go to hashira (down here): %v", err)
	}
	layered.Invalidate(id)
	layered.InvalidateAll()
}

func TestBuildRegistryNeedsNoStaticTenantsWithHashira(t *testing.T) {
	if _, err := buildRegistry(newHashiraConfig(""), "postgres://localhost/kumi"); err != nil {
		t.Fatal(err)
	}
	if _, err := buildRegistry(Config{Tenancy: tenancy.Config{Mode: tenancy.ModeShared}}, "postgres://localhost/kumi"); err == nil {
		t.Fatal("static source without tenants must be refused")
	}
}
