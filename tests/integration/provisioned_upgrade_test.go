//go:build integration

package integration

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-labs/kumi-core/go/ids"
	"github.com/kumi-labs/kumi-tenancy/go/tenancy"

	"github.com/kumi-labs/core-kura/internal/platform/migrate"
	"github.com/kumi-labs/core-kura/internal/platform/provision"
	"github.com/kumi-labs/core-kura/internal/platform/registry"
	"github.com/kumi-labs/core-kura/migrations"
)

func TestDeployUpgradesTenantsTheProvisionerCreated(t *testing.T) {
	ctx := context.Background()
	adminURL := createEmptyDatabase(t, "kura_upgrade")
	old := buildPreviousRelease(t)
	for _, base := range []string{"static_a", "hashira_b", "orphan_c"} {
		migrateWith(t, adminURL, old, migrate.Options{BaseSchemas: []string{base}})
	}
	conn := connect(t, adminURL)
	if err := registry.Mark(ctx, conn, tenancy.Tenant{ID: ids.NewV7(), Resources: tenancy.Resources{Schema: "hashira_b"}}); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	job, err := migrate.New(slog.New(slog.NewJSONHandler(&logs, nil)), migrate.Options{
		DatabaseURL: adminURL, AppRole: appUser, Source: migrations.FS, GoMigrations: migrations.Go, BaseSchemas: []string{"static_a"}, IncludeProvisioned: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	provisioner, err := provision.New(slog.New(slog.DiscardHandler), provision.Options{DatabaseURL: adminURL, AppRole: appUser})
	if err != nil {
		t.Fatal(err)
	}
	var deploy sync.WaitGroup
	errs := make([]error, 2)
	deploy.Go(func() { errs[0] = job.Up(ctx) })
	deploy.Go(func() { errs[1] = provisioner.UpgradeProvisioned(ctx) })
	deploy.Wait()
	if err = errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	for _, base := range []string{"static_a", "hashira_b"} {
		for _, group := range migrate.Groups {
			if got, want := readVersions(t, conn, base, group), listVersions(t, group); !slices.Equal(got, want) {
				t.Errorf("%s_%s: want versions %v, got %v", base, group, want, got)
			}
		}
	}
	if got, want := readVersions(t, conn, "orphan_c", "ledger"), listVersions(t, "ledger"); slices.Equal(got, want) {
		t.Error("want a schema nobody marked left alone")
	}
	if warnings := strings.Count(logs.String(), "is not marked"); warnings != 1 || !strings.Contains(logs.String(), `"db_schema":"orphan_c_ledger"`) {
		t.Errorf("want only the unmarked schema reported by migrate up, got %d warnings in %s", warnings, logs.String())
	}
	statuses, err := job.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(statuses, func(s migrate.MigrationStatus) bool { return s.Schema == "hashira_b_read" && s.Applied }) {
		t.Error("want the provisioned tenant listed by migrate status")
	}
}

func TestStaticTenantsAloneStillMigrate(t *testing.T) {
	adminURL := createEmptyDatabase(t, "kura_byoc")
	migrateWith(t, adminURL, migrations.FS, migrate.Options{BaseSchemas: []string{"kura"}, GoMigrations: migrations.Go, IncludeProvisioned: true})
	assertMigrated(t, connect(t, adminURL), "kura")
	provisioner, err := provision.New(slog.New(slog.DiscardHandler), provision.Options{DatabaseURL: createEmptyDatabase(t, "kura_empty"), AppRole: appUser})
	if err != nil {
		t.Fatal(err)
	}
	if err := provisioner.UpgradeProvisioned(context.Background()); err != nil {
		t.Errorf("want nothing to upgrade without provisioned tenants, got %v", err)
	}
}

func migrateWith(t *testing.T, adminURL string, source fs.FS, opts migrate.Options) {
	t.Helper()
	opts.DatabaseURL, opts.AppRole, opts.Source = adminURL, appUser, source
	migrator, err := migrate.New(slog.New(slog.DiscardHandler), opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := migrator.Up(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func readVersions(t *testing.T, conn *pgx.Conn, base, group string) []string {
	t.Helper()
	return queryStrings(t, conn, `SELECT version_id::text AS version FROM `+migrate.BuildSchemaName(base, group)+`.`+migrate.VersionTable+` WHERE version_id > 0 ORDER BY version_id`)
}

// buildPreviousRelease is the migrations without the newest file of every group that has more than one, as a
// tenant provisioned by an older release has them.
func buildPreviousRelease(t *testing.T) fs.FS {
	t.Helper()
	old := fstest.MapFS{}
	dropped := 0
	for _, group := range migrate.Groups {
		files, err := migrations.FS.ReadDir(group)
		if err != nil {
			t.Fatal(err)
		}
		if len(files) > 1 {
			files = files[:len(files)-1]
			dropped++
		}
		for _, f := range files {
			name := path.Join(group, f.Name())
			data, err := migrations.FS.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			old[name] = &fstest.MapFile{Data: data}
		}
	}
	if dropped == 0 {
		t.Fatal("no group has a migration to leave out")
	}
	return old
}
