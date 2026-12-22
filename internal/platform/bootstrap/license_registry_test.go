package bootstrap

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-license/go/license"
	"github.com/kumi-blocks/libs/kumi-license/go/license/licensetest"
	tenantregistry "github.com/kumi-blocks/libs/kumi-tenancy/go/registry"
	"github.com/kumi-blocks/libs/kumi-testkit/go/tenanttest"
)

func buildPairedLicense(t *testing.T, tenantsFile string) license.License {
	t.Helper()
	l := licensetest.BuildLicense([]string{"kura"}, time.Now().Add(-48*time.Hour), time.Now().Add(24*time.Hour))
	if tenantsFile == "" {
		return l
	}
	raw, err := os.ReadFile(tenantsFile)
	if err != nil {
		t.Fatal(err)
	}
	l.RegistrySHA256 = license.HashRegistry(raw)
	return l
}

// newRegistryChecker has a license issued with tenantsFile, or the license of our own SaaS when it is empty.
func newRegistryChecker(t *testing.T, tenantsFile string) *license.Checker {
	t.Helper()
	issuer := licensetest.NewIssuer(t)
	path := filepath.Join(t.TempDir(), "license.jwt")
	replaceLicense(t, issuer, path, buildPairedLicense(t, tenantsFile))
	checker, err := NewLicenseChecker(license.Config{File: path, CheckEvery: time.Hour}, issuer.BuildVerifier(t), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return checker
}

func appendToFile(t *testing.T, path, text string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(bytes.Clone(raw), text...), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRunRefusesALicenseThatIsNotThePairOfTheTenants(t *testing.T) {
	editedFile := writeTenantsFile(t)
	edited := buildPairedLicense(t, editedFile)
	appendToFile(t, editedFile, " ")
	goodFile := writeTenantsFile(t)
	cases := map[string]struct {
		feed, file string
		license    license.License
		want       error
	}{
		"one more space in the file":     {"file", editedFile, edited, license.ErrRegistryMismatch},
		"saas license with a file":       {"file", goodFile, buildPairedLicense(t, ""), license.ErrRegistryMode},
		"license of a file with a topic": {"kafka", "", buildPairedLicense(t, goodFile), license.ErrRegistryMode},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			issuer := licensetest.NewIssuer(t)
			path := filepath.Join(t.TempDir(), "license.jwt")
			replaceLicense(t, issuer, path, tc.license)
			for key, value := range map[string]string{
				"RUN_MODE": "worker", "KURA_WORKERS": "relay", "DATABASE_URL": "postgres://kura_app@localhost:1/kura", "KAFKA_BROKERS": "localhost:1",
				"TENANCY_FEED": tc.feed, "TENANCY_FEED_FILE": tc.file, "LICENSE_FILE": path, "ADMIN_ADDR": "127.0.0.1:0", "OTEL_SDK_DISABLED": "true",
			} {
				t.Setenv(key, value)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := Run(ctx, "test", WithLicenseVerifier(issuer.BuildVerifier(t))); !errors.Is(err, tc.want) {
				t.Fatalf("Run = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestTheUpgradeDoesNotLookAtTheTenants(t *testing.T) {
	issuer := licensetest.NewIssuer(t)
	path := filepath.Join(t.TempDir(), "license.jwt")
	replaceLicense(t, issuer, path, buildPairedLicense(t, writeTenantsFile(t)))
	cfg := license.Config{File: path, CheckEvery: time.Hour}
	if err := RequireUpgradeLicense(context.Background(), cfg, issuer.BuildVerifier(t), slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("migrate up refused a license with registry_sha256: %v", err)
	}
}

func TestAReloadKeepsTheLastGoodTenantsUntilTheNewPairIsWhole(t *testing.T) {
	ctx := context.Background()
	logger := slog.New(slog.DiscardHandler)
	tenants := tenanttest.NewFixture(tenantProduct, 1)
	tenantsFile := filepath.Join(t.TempDir(), "tenants.json")
	if err := tenants.WriteFile(tenantsFile); err != nil {
		t.Fatal(err)
	}
	issuer := licensetest.NewIssuer(t)
	licenseFile := filepath.Join(t.TempDir(), "license.jwt")
	replaceLicense(t, issuer, licenseFile, buildPairedLicense(t, tenantsFile))
	checker, err := NewLicenseChecker(license.Config{File: licenseFile, CheckEvery: time.Hour}, issuer.BuildVerifier(t), logger)
	if err != nil {
		t.Fatal(err)
	}
	reg, feed, err := buildTenantRegistry(Config{Registry: tenantregistry.Config{Feed: tenantregistry.FeedFile, File: tenantsFile}}, checker, logger)
	if err != nil {
		t.Fatal(err)
	}
	fileFeed, ok := feed.(*tenantregistry.FileFeed)
	if !ok {
		t.Fatalf("feed is %T", feed)
	}

	added := tenants.AddTenant(tenanttest.NewTenant())
	if err := tenants.WriteFile(tenantsFile); err != nil {
		t.Fatal(err)
	}
	if err := fileFeed.Reload(ctx); !errors.Is(err, license.ErrRegistryMismatch) {
		t.Fatalf("reload with half of the pair = %v", err)
	}
	if _, found := reg.Lookup(added.ID); found || len(reg.ListTenants()) != 1 || checker.ReadStatus().RegistryMatches {
		t.Fatalf("tenants = %v, matches = %v, want the last good registry and a mismatch", reg.ListTenants(), checker.ReadStatus().RegistryMatches)
	}

	replaceLicense(t, issuer, licenseFile, buildPairedLicense(t, tenantsFile))
	if err := fileFeed.Reload(ctx); err != nil {
		t.Fatalf("reload with the whole pair: %v", err)
	}
	if _, found := reg.Lookup(added.ID); !found || !checker.ReadStatus().RegistryMatches {
		t.Fatal("the new pair is not in use")
	}
}
