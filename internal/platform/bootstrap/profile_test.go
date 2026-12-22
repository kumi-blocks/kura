package bootstrap

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-runtime/go/config"
	tenantregistry "github.com/kumi-blocks/libs/kumi-tenancy/go/registry"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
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
	if cfg.Auth.JWKSURL != "http://devbox:8085/.well-known/jwks.json" {
		t.Errorf("jwks %q", cfg.Auth.JWKSURL)
	}
	if cfg.Schema != "kura" || cfg.Registry.Feed != tenantregistry.FeedFile || cfg.Registry.File != "config/tenants.json" {
		t.Errorf("schema %q feed %q file %q", cfg.Schema, cfg.Registry.Feed, cfg.Registry.File)
	}
	if got := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"); got != "http://devbox:4318" {
		t.Errorf("OTEL_EXPORTER_OTLP_ENDPOINT = %q", got)
	}
	if _, _, err := parseSelectors(cfg); err != nil {
		t.Errorf("selectors: %v", err)
	}
}

func TestRepositoryTenantsFileHasTheDevTenantsWithKura(t *testing.T) {
	records, err := tenantregistry.ReadFile(filepath.Join(profileDir, "tenants.json"))
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(records))
	for _, rec := range records {
		if _, ok := rec.Products[tenantProduct]; !ok || rec.Status != tenancy.StatusActive {
			t.Errorf("tenant %s: status %s products %v, want active with kura", rec.TenantID, rec.Status, rec.Products)
		}
		got = append(got, rec.TenantID.String())
	}
	if want := []string{"01990000-0000-7000-8000-00000000000a", "01990000-0000-7000-8000-00000000000b"}; !slices.Equal(got, want) {
		t.Errorf("tenants %v, want %v", got, want)
	}
}

func TestRepositoryTenantsFileHasTheBytesTheLicenseHashes(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(profileDir, "tenants.json"))
	if err != nil {
		t.Fatal(err)
	}
	records, err := tenantregistry.ParseFile(raw)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := tenantregistry.EncodeFile(records)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, encoded) {
		t.Errorf("config/tenants.json is not what registry.EncodeFile writes:\n%s", encoded)
	}
	for _, rec := range records {
		for _, extension := range []string{"kiroku", "nagare"} {
			if !rec.Extensions[extension].AlwaysOn {
				t.Errorf("tenant %s: extension %s is not always on", rec.TenantID, extension)
			}
		}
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
	if cfg.KafkaGroupSuffix != "" || cfg.Schema != "kura" || cfg.Registry.Feed != tenantregistry.FeedFile || cfg.Registry.File != "/etc/kumi/tenancy/tenants.json" {
		t.Errorf("suffix %q schema %q feed %q file %q", cfg.KafkaGroupSuffix, cfg.Schema, cfg.Registry.Feed, cfg.Registry.File)
	}
}
