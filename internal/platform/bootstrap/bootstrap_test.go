package bootstrap

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

func TestBuildAuthenticationNeedsTheJWKSIssuerAndAudience(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	valid := auth.Config{JWKSURL: "http://dev-issuer:8085/.well-known/jwks.json", Issuer: "http://dev-issuer:8085", Audience: "kura"}
	if _, _, err := BuildAuthentication(valid, tenancy.Config{}, nil, logger); err != nil {
		t.Fatalf("valid config: %v", err)
	}
	for name, change := range map[string]func(*auth.Config){
		"no jwks":     func(c *auth.Config) { c.JWKSURL = "" },
		"no issuer":   func(c *auth.Config) { c.Issuer = "" },
		"no audience": func(c *auth.Config) { c.Audience = "" },
	} {
		cfg := valid
		change(&cfg)
		if _, _, err := BuildAuthentication(cfg, tenancy.Config{}, nil, logger); err == nil {
			t.Errorf("%s: want startup to fail", name)
		}
	}
}

func TestBuildAuthenticationWithAnExternalIssuer(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	external := auth.Config{JWKSURL: "http://idp:8080/certs", Issuer: "http://idp:8080/realms/byoc", Audience: "kura", Profile: auth.ProfileExternal}
	single := tenancy.Config{Mode: tenancy.ModeSingle, TenantID: "01990000-0000-7000-8000-00000000000a", Schema: "tenant_a"}
	cases := []struct {
		name    string
		auth    auth.Config
		tenancy tenancy.Config
		wantErr bool
	}{
		{"single tenant", external, single, false},
		{"shared tenancy opt-in", withSharedTenancy(external), tenancy.Config{Mode: tenancy.ModeShared}, false},
		{"shared tenancy without the opt-in", external, tenancy.Config{Mode: tenancy.ModeShared}, true},
		{"single tenant with an invalid tenant id", external, tenancy.Config{Mode: tenancy.ModeSingle, TenantID: "tenant-a"}, true},
		{"opt-in and single tenant together", withSharedTenancy(external), single, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := BuildAuthentication(tc.auth, tc.tenancy, nil, logger)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func withSharedTenancy(cfg auth.Config) auth.Config {
	cfg.ExternalSharedTenancy = true
	return cfg
}

func TestValidateRotationBrokersRefusesAnExternalIssuer(t *testing.T) {
	brokers := []string{"redpanda:9092"}
	if err := validateRotationBrokers(Config{Auth: auth.Config{Profile: auth.ProfileKumi}, AuthRotationBrokers: brokers}); err != nil {
		t.Fatalf("kumi profile: %v", err)
	}
	if err := validateRotationBrokers(Config{Auth: auth.Config{Profile: auth.ProfileExternal}}); err != nil {
		t.Fatalf("external profile without brokers: %v", err)
	}
	if err := validateRotationBrokers(Config{Auth: auth.Config{Profile: auth.ProfileExternal}, AuthRotationBrokers: brokers}); err == nil {
		t.Fatal("want an error for an external issuer with rotation brokers")
	}
}

func TestNewProducerNeedsBrokers(t *testing.T) {
	if _, err := newProducer(Config{}); err == nil {
		t.Error("want error without KAFKA_BROKERS")
	}
}

func TestCheckHealthFollowsReadiness(t *testing.T) {
	status := http.StatusOK
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/readyz" {
			t.Errorf("path = %s", r.URL.Path)
		}
		w.WriteHeader(status)
	}))
	defer server.Close()
	t.Setenv("ADMIN_ADDR", strings.TrimPrefix(server.URL, "http://"))

	if err := CheckHealth(context.Background()); err != nil {
		t.Fatalf("ready: %v", err)
	}
	status = http.StatusServiceUnavailable
	if err := CheckHealth(context.Background()); err == nil {
		t.Error("want error when not ready")
	}
}
