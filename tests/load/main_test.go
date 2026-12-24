//go:build integration && load

package load

import (
	"context"
	"log/slog"
	"os"
	"testing"

	"github.com/kumi-blocks/libs/kumi-testkit/go"
	"github.com/kumi-blocks/libs/kumi-testkit/go/pgtest"
	"github.com/kumi-blocks/libs/kumi-testkit/go/tenanttest"
	"github.com/testcontainers/testcontainers-go"

	"github.com/kumi-blocks/kura/internal/platform/migrate"
	"github.com/kumi-blocks/kura/migrations"
)

const productSchema = "kura"

var (
	server  *pgtest.Server
	tenants = tenanttest.NewFixture("kura", 0)
)

func TestMain(m *testing.M) {
	os.Exit(testkit.Run(m, setUp))
}

// setUp turns on the fsync that Testcontainers turns off: a posting waits for the disk with its balances locked.
func setUp(ctx context.Context, teardown *testkit.Teardown) error {
	var err error
	server, err = pgtest.Start(ctx, testcontainers.WithCmd(
		"postgres", "-c", "fsync=on", "-c", "shared_buffers=1GB", "-c", "max_wal_size=8GB", "-c", "track_wal_io_timing=on",
		"-c", "shared_preload_libraries=pg_stat_statements", "-c", "pg_stat_statements.track_planning=on",
	))
	if err != nil {
		return err
	}
	teardown.Add(server.Terminate)
	migrator, err := migrate.New(slog.New(slog.DiscardHandler), migrate.Options{
		DatabaseURL:  server.AdminURL,
		AppRole:      pgtest.AppRole,
		Source:       migrations.FS,
		GoMigrations: migrations.Go,
		Schema:       productSchema,
	})
	if err != nil {
		return err
	}
	if err = migrator.Up(ctx); err != nil {
		return err
	}
	return server.Exec(ctx, "CREATE EXTENSION pg_stat_statements SCHEMA public")
}
