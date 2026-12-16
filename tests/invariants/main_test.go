//go:build integration

package invariants

import (
	"context"
	"log/slog"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/kumi-blocks/libs/kumi-testkit/go"
	"github.com/kumi-blocks/libs/kumi-testkit/go/pgtest"
	"github.com/kumi-blocks/libs/kumi-testkit/go/tenanttest"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/kumi-blocks/kura/internal/platform/migrate"
	"github.com/kumi-blocks/kura/migrations"
)

const databaseName = "kura_invariants"

var (
	tenantA = tenanttest.NewTenant("inv_a")
	tenantB = tenanttest.NewTenant("inv_b")
	appPool *pgxpool.Pool
	appDB   *postgres.DB
)

func TestMain(m *testing.M) {
	os.Exit(testkit.Run(m, setUp))
}

func setUp(ctx context.Context, teardown *testkit.Teardown) error {
	server, err := pgtest.Start(ctx, tcpostgres.WithDatabase(databaseName))
	if err != nil {
		return err
	}
	teardown.Add(server.Terminate)
	if err = applyMigrations(ctx, server.AdminURL, tenantA, tenantB); err != nil {
		return err
	}
	appPool, err = postgres.NewPool(ctx, postgres.Config{URL: server.AppURL, MaxConns: 40, MinConns: 1})
	if err != nil {
		return err
	}
	teardown.Add(appPool.Close)
	appDB = postgres.NewDB(appPool, postgres.WithSchemaSuffixes("ledger", "catalog"))
	return nil
}

func applyMigrations(ctx context.Context, adminURL string, tenants ...tenancy.Tenant) error {
	schemas := make([]string, 0, len(tenants))
	for _, tenant := range tenants {
		schemas = append(schemas, tenant.Resources.Schema)
	}
	migrator, err := migrate.New(slog.New(slog.DiscardHandler), migrate.Options{
		DatabaseURL:  adminURL,
		AppRole:      pgtest.AppRole,
		Source:       migrations.FS,
		GoMigrations: migrations.Go,
		BaseSchemas:  schemas,
	})
	if err != nil {
		return err
	}
	return migrator.Up(ctx)
}
