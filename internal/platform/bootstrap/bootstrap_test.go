package bootstrap

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
)

func TestBuildAuthenticationNeedsTheJWKSIssuerAndAudience(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	valid := auth.Config{JWKSURL: "http://dev-issuer:8085/.well-known/jwks.json", Issuer: "http://dev-issuer:8085", Audience: "kura"}
	if _, _, err := BuildAuthentication(valid, nil, logger); err != nil {
		t.Fatalf("valid config: %v", err)
	}
	for name, change := range map[string]func(*auth.Config){
		"no jwks":     func(c *auth.Config) { c.JWKSURL = "" },
		"no issuer":   func(c *auth.Config) { c.Issuer = "" },
		"no audience": func(c *auth.Config) { c.Audience = "" },
	} {
		cfg := valid
		change(&cfg)
		if _, _, err := BuildAuthentication(cfg, nil, logger); err == nil {
			t.Errorf("%s: want startup to fail", name)
		}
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
