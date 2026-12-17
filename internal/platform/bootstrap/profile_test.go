package bootstrap

import (
	"bufio"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-runtime/go/config"
)

const profileDir = "../../../config"

func isolateProfile(t *testing.T, profile string) {
	t.Helper()
	f, err := os.Open(filepath.Join(profileDir, profile+".env"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		key, _, ok := strings.Cut(scanner.Text(), "=")
		if !ok || strings.HasPrefix(key, "#") {
			continue
		}
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv(config.ProfileVar, profile)
	t.Setenv(config.ConfigDirVar, profileDir)
}

func TestLocalProfileTargetsTheDevEnvironmentWithIsolation(t *testing.T) {
	isolateProfile(t, config.ProfileLocal)
	t.Setenv("KUMI_DEV_HOST", "devbox")
	t.Setenv(config.DevUserVar, "ana")
	t.Setenv("KUMI_LICENSE_DIR", "/licenses")
	cfg, err := config.Load[Config]()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.License.File != "/licenses/license.jwt" {
		t.Errorf("LICENSE_FILE = %q", cfg.License.File)
	}
	if want := "postgres://kura_app:kura_app@devbox:5432/kura_ana?sslmode=disable"; cfg.Database.URL != want {
		t.Errorf("DATABASE_URL = %q, want %q", cfg.Database.URL, want)
	}
	if !slices.Equal(cfg.KafkaBrokers, []string{"devbox:19092"}) || cfg.KafkaGroupSuffix != "-ana" {
		t.Errorf("kafka = %v suffix %q", cfg.KafkaBrokers, cfg.KafkaGroupSuffix)
	}
	if cfg.Hashira.URL != "http://devbox:8100" || cfg.Auth.JWKSURL != "http://devbox:8085/.well-known/jwks.json" {
		t.Errorf("hashira %q jwks %q", cfg.Hashira.URL, cfg.Auth.JWKSURL)
	}
	if got := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"); got != "http://devbox:4318" {
		t.Errorf("OTEL_EXPORTER_OTLP_ENDPOINT = %q", got)
	}
	if _, _, err := parseSelectors(cfg); err != nil {
		t.Errorf("selectors: %v", err)
	}
	if err := cfg.Tenancy.ValidateSource(); err != nil {
		t.Errorf("tenancy: %v", err)
	}
}

func TestLocalProfileNeedsTheDevHost(t *testing.T) {
	isolateProfile(t, config.ProfileLocal)
	t.Setenv("KUMI_DEV_HOST", "")
	t.Setenv(config.DevUserVar, "ana")
	if _, err := config.Load[Config](); err == nil || !strings.Contains(err.Error(), "KUMI_DEV_HOST") {
		t.Fatalf("want KUMI_DEV_HOST error, got %v", err)
	}
}

func TestDevProfileUsesClusterAddressesAndEnvWins(t *testing.T) {
	isolateProfile(t, config.ProfileDev)
	t.Setenv("KAFKA_BROKERS", "override:9092")
	cfg, err := config.Load[Config]()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cfg.KafkaBrokers, []string{"override:9092"}) {
		t.Errorf("env must win over the profile, got %v", cfg.KafkaBrokers)
	}
	if cfg.KafkaGroupSuffix != "" || cfg.Hashira.URL != "http://platform-hashira-tenants-api:8080" {
		t.Errorf("suffix %q hashira %q", cfg.KafkaGroupSuffix, cfg.Hashira.URL)
	}
}
