//go:build integration

package integration

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"os"
	"testing"

	"github.com/kumi-blocks/libs/kumi-auth/go/revocation"
	"github.com/kumi-blocks/libs/kumi-events/go/consumer"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/kumi-blocks/libs/kumi-testkit/go"
	"github.com/kumi-blocks/libs/kumi-testkit/go/kafkatest"
	"github.com/kumi-blocks/libs/kumi-testkit/go/pgtest"
	"github.com/kumi-blocks/libs/kumi-testkit/go/tenanttest"

	"github.com/kumi-blocks/kura/internal/platform/migrate"
	"github.com/kumi-blocks/kura/internal/projection/projector"
	"github.com/kumi-blocks/kura/migrations"
)

const (
	tenantSchemaA   = "tenant_a"
	tenantSchemaB   = "tenant_b"
	singleSchema    = "kura"
	appUser         = pgtest.AppRole
	jobsUser        = "kura_jobs"
	jobsPassword    = "kura_jobs"
	topicPartitions = 3
)

type database struct {
	adminURL string
	appURL   string
	jobsURL  string
}

var (
	postgresServer *pgtest.Server
	broker         *kafkatest.Broker
	shared         database
	single         database
	sharedTenants  *tenanttest.Fixture
	sharedTenancy  tenancy.Config
)

func TestMain(m *testing.M) {
	os.Exit(testkit.Run(m, setUp))
}

func setUp(ctx context.Context, teardown *testkit.Teardown) error {
	started := make(chan error, 1)
	go func() {
		var err error
		broker, err = kafkatest.Start(ctx)
		if err == nil {
			err = broker.CreateTopics(ctx, topicPartitions, listKuraTopics()...)
		}
		started <- err
	}()
	var err error
	postgresServer, err = pgtest.Start(ctx)
	if postgresServer != nil {
		teardown.Add(postgresServer.Terminate)
	}
	brokerErr := <-started
	if broker != nil {
		teardown.Add(broker.Terminate)
	}
	if err = errors.Join(err, brokerErr); err != nil {
		return err
	}
	if err = postgresServer.Exec(ctx, "CREATE ROLE "+jobsUser+" LOGIN NOSUPERUSER NOBYPASSRLS PASSWORD '"+jobsPassword+"'"); err != nil {
		return err
	}
	if sharedTenants, err = tenanttest.NewShared(tenantSchemaA, tenantSchemaB); err != nil {
		return err
	}
	sharedTenancy = sharedTenants.Config
	singleTenant, err := tenanttest.NewSingle(singleSchema)
	if err != nil {
		return err
	}
	if shared, err = createMigratedDatabase(ctx, "kura_shared", sharedTenants); err != nil {
		return err
	}
	single, err = createMigratedDatabase(ctx, "kura_single", singleTenant)
	return err
}

func createMigratedDatabase(ctx context.Context, name string, tenants *tenanttest.Fixture) (database, error) {
	db, err := postgresServer.CreateDatabase(ctx, name)
	if err != nil {
		return database{}, err
	}
	if err = applyMigrations(ctx, db.AdminURL, tenants.ListSchemas()); err != nil {
		return database{}, err
	}
	jobsURL, err := url.Parse(db.AppURL)
	if err != nil {
		return database{}, err
	}
	jobsURL.User = url.UserPassword(jobsUser, jobsPassword)
	return database{adminURL: db.AdminURL, appURL: db.AppURL, jobsURL: jobsURL.String()}, nil
}

func applyMigrations(ctx context.Context, adminURL string, schemas []string) error {
	migrator, err := newMigrator(adminURL, appUser, schemas)
	if err != nil {
		return err
	}
	return migrator.Up(ctx)
}

func newMigrator(adminURL, appRole string, schemas []string) (*migrate.Migrator, error) {
	return migrate.New(slog.New(slog.DiscardHandler), migrate.Options{
		DatabaseURL:  adminURL,
		AppRole:      appRole,
		JobsRole:     jobsUser,
		Source:       migrations.FS,
		GoMigrations: migrations.Go,
		BaseSchemas:  schemas,
	})
}

func listKuraTopics() []string {
	return []string{
		"kura.ledger.v1", "kura.asset.v1", "kura.account.v1", "kura.balance_key.v1", "kura.transaction.v1", "kura.hold.v1",
		"kura.holder.v1", "kura.route.v1", "kura.fee_package.v1", "kura.scheduled_transaction.v1", "kura.daily_close.v1", relayTopic,
		consumer.BuildRetryTopic(projector.ConsumerName), consumer.BuildDeadLetterTopic(projector.ConsumerName), revocation.DefaultTopic,
	}
}
