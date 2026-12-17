package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-auth/go/rotation"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/relay"
	"github.com/kumi-blocks/libs/kumi-runtime/go/app"
	"github.com/kumi-blocks/libs/kumi-runtime/go/config"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

const (
	serviceName   = "core-kura"
	eventSource   = "kumi/core-kura"
	relayInterval = time.Second
)

func Run(ctx context.Context, version string) error {
	a, err := app.New(ctx, app.Options{ServiceName: serviceName, Version: version})
	if err != nil {
		return err
	}
	cfg, err := config.Load[Config]()
	if err != nil {
		return err
	}
	sel, err := parseSelection(cfg, a.RunMode().RunsAPI(), a.RunMode().RunsWorker())
	if err != nil {
		return err
	}
	resolver, err := buildResolver(cfg, a.Logger())
	if err != nil {
		return err
	}
	if err = addTenantWatcher(a, cfg, resolver); err != nil {
		return err
	}
	dbs, err := openDatabases(ctx, a, cfg, sel.usesWriteDB(), sel.usesReadDB())
	if err != nil {
		return err
	}
	defer dbs.close()
	closeComponents, err := addComponents(a, cfg, resolver, dbs, sel)
	if err != nil {
		return err
	}
	defer closeComponents()
	return a.Run(ctx)
}

// selection is what this process runs: RUN_MODE picks API and worker, the selectors pick inside each.
type selection struct {
	api      bool
	worker   bool
	surfaces Surfaces
	workers  Workers
}

func (s selection) usesWriteDB() bool {
	return (s.api && s.surfaces.Write) || (s.worker && (s.workers.Relay || s.workers.Holds || s.workers.Scheduler || s.workers.Closing))
}

func (s selection) usesReadDB() bool {
	return (s.api && s.surfaces.Query) || (s.worker && s.workers.Projector)
}

func parseSelection(cfg Config, api, worker bool) (selection, error) {
	surfaces, workers, err := parseSelectors(cfg)
	return selection{api: api, worker: worker, surfaces: surfaces, workers: workers}, err
}

func addComponents(a *app.App, cfg Config, resolver tenancy.Resolver, dbs databases, sel selection) (func(), error) {
	if sel.api {
		if err := addAPI(a, cfg, resolver, dbs, sel.surfaces); err != nil {
			return nil, err
		}
	}
	if !sel.worker {
		return func() {}, nil
	}
	return addWorkers(a, cfg, resolver, dbs, sel.workers)
}

func parseSelectors(cfg Config) (Surfaces, Workers, error) {
	surfaces, err := ParseSurfaces(cfg.APISurfaces)
	if err != nil {
		return Surfaces{}, Workers{}, err
	}
	workers, err := ParseWorkers(cfg.Workers)
	return surfaces, workers, err
}

type databases struct {
	write *postgres.DB
	read  *postgres.DB
	pools []*pgxpool.Pool
}

func (d databases) close() {
	for _, pool := range d.pools {
		pool.Close()
	}
}

// openDatabases opens only the pools the selected surfaces and workers use. The read side shares the
// write pool unless READ_DATABASE_URL points somewhere else (ADR-0004).
func openDatabases(ctx context.Context, a *app.App, cfg Config, needsWrite, needsRead bool) (databases, error) {
	var dbs databases
	var writePool *pgxpool.Pool
	if needsWrite || (needsRead && sharesWritePool(cfg)) {
		pool, err := postgres.NewPool(ctx, cfg.Database)
		if err != nil {
			return dbs, err
		}
		writePool = pool
		dbs.pools = append(dbs.pools, pool)
		a.AddReadinessCheck("postgres", postgres.NewReadinessCheck(pool))
		dbs.write = postgres.NewDB(pool, postgres.WithSchemaSuffixes("ledger", "catalog", holdersSchemaSuffix))
	}
	if !needsRead {
		return dbs, nil
	}
	readPool := writePool
	if !sharesWritePool(cfg) {
		readCfg := cfg.Database
		readCfg.URL = cfg.ReadDatabaseURL
		pool, err := postgres.NewPool(ctx, readCfg)
		if err != nil {
			dbs.close()
			return databases{}, err
		}
		readPool = pool
		dbs.pools = append(dbs.pools, pool)
		a.AddReadinessCheck("postgres-read", postgres.NewReadinessCheck(pool))
	}
	dbs.read = postgres.NewDB(readPool, postgres.WithSchemaSuffixes(readSchemaSuffix))
	return dbs, nil
}

func sharesWritePool(cfg Config) bool {
	return cfg.ReadDatabaseURL == "" || cfg.ReadDatabaseURL == cfg.Database.URL
}

func addAPI(a *app.App, cfg Config, resolver tenancy.Resolver, dbs databases, surfaces Surfaces) error {
	if err := validateRotationBrokers(cfg); err != nil {
		return err
	}
	authenticate, keys, err := BuildAuthentication(cfg.Auth, cfg.Tenancy, resolver, a.Logger())
	if err != nil {
		return err
	}
	if err := addKeyRotationWatcher(a, cfg.AuthRotationBrokers, keys); err != nil {
		return err
	}
	var server APIServer
	if surfaces.Write {
		server.TransactionRoutes = NewTransactionRoutes(dbs.write, a.Logger())
		server.HoldRoutes = NewHoldRoutes(dbs.write, a.Logger())
		server.ScheduledTransactionRoutes = NewScheduledTransactionRoutes(dbs.write, a.Logger())
		server.ReversalRoutes = NewReversalRoutes(dbs.write, a.Logger())
		server.CatalogRoutes = NewCatalogRoutes(dbs.write, a.Logger())
		server.HolderRoutes = NewHolderRoutes(dbs.write, a.Logger())
		server.FeeRoutes = NewFeeRoutes(dbs.write, a.Logger())
	}
	if surfaces.Query {
		server.QueryRoutes = NewQueryRoutes(dbs.read, a.Logger())
	}
	a.AddHTTPAPI("http-api", httpkit.NewRouter(a.Logger(), authenticate, &server))
	return nil
}

func addWorkers(a *app.App, cfg Config, resolver tenancy.Resolver, dbs databases, workers Workers) (func(), error) {
	if (workers.Relay || workers.Projector || workers.Provisioner) && len(cfg.KafkaBrokers) == 0 {
		return nil, errors.New("KAFKA_BROKERS is required to run the relay, projector and provisioner workers")
	}
	if err := addDatabaseWorkers(a, cfg, dbs, workers); err != nil {
		return nil, err
	}
	closeAll := func() {}
	if workers.Relay {
		producer, err := newProducer(cfg)
		if err != nil {
			return nil, err
		}
		closeAll = producer.Close
		if err := addOutboxRelays(a, cfg, dbs.write, producer); err != nil {
			producer.Close()
			return nil, err
		}
	}
	if workers.Provisioner {
		if err := addProvisioner(a, cfg); err != nil {
			closeAll()
			return nil, err
		}
	}
	if workers.Projector {
		projector, err := NewProjectorConsumer(dbs.read, cfg.KafkaBrokers, cfg.KafkaGroupSuffix, resolver, a.Logger())
		if err != nil {
			closeAll()
			return nil, err
		}
		a.AddWorker(projector)
	}
	return closeAll, nil
}

// addDatabaseWorkers adds the workers that only talk to Postgres.
func addDatabaseWorkers(a *app.App, cfg Config, dbs databases, workers Workers) error {
	if workers.Partitions {
		if err := addPartitionMaintainer(a, cfg); err != nil {
			return err
		}
	}
	if workers.Holds {
		if err := addHoldExpiry(a, cfg, dbs.write); err != nil {
			return err
		}
	}
	if workers.Scheduler {
		if err := addScheduler(a, cfg, dbs.write); err != nil {
			return err
		}
	}
	if workers.Closing {
		if err := addDailyCloses(a, cfg, dbs.write); err != nil {
			return err
		}
	}
	return nil
}

// BuildAuthentication validates tokens against the configured issuer. With AUTH_PROFILE=external and
// TENANCY_MODE=single, every token belongs to TENANCY_TENANT_ID.
func BuildAuthentication(cfg auth.Config, tenancyCfg tenancy.Config, resolver tenancy.Resolver, logger *slog.Logger) (func(http.Handler) http.Handler, *auth.RemoteKeySet, error) {
	if err := cfg.Validate(); err != nil {
		return nil, nil, fmt.Errorf("token validation: %w", err)
	}
	opts, err := buildVerifierOptions(cfg, tenancyCfg)
	if err != nil {
		return nil, nil, fmt.Errorf("token validation: %w", err)
	}
	keys := auth.NewRemoteKeySet(cfg.JWKSURL, auth.WithRefresh(cfg.JWKSRefreshEvery, cfg.JWKSMinRefreshWait))
	verifier, err := auth.NewVerifier(keys, cfg.Issuer, cfg.Audience, cfg.Leeway, opts...)
	if err != nil {
		return nil, nil, fmt.Errorf("token validation: %w", err)
	}
	logger.Info("validating tokens against jwks", "jwks_url", cfg.JWKSURL, "issuer", cfg.Issuer, "audience", cfg.Audience, "profile", cfg.Profile)
	authenticate, err := httpkit.NewAuthentication(verifier, resolver, logger)
	return authenticate, keys, err
}

func buildVerifierOptions(cfg auth.Config, tenancyCfg tenancy.Config) ([]auth.VerifierOption, error) {
	opts := cfg.BuildVerifierOptions()
	if tenancyCfg.Mode != tenancy.ModeSingle {
		return opts, nil
	}
	tenantID, err := ids.Parse(tenancyCfg.TenantID)
	if err != nil {
		return nil, fmt.Errorf("TENANCY_TENANT_ID: %w", err)
	}
	return append(opts, auth.WithSingleTenant(tenantID)), nil
}

func validateRotationBrokers(cfg Config) error {
	if cfg.Auth.Profile == auth.ProfileExternal && len(cfg.AuthRotationBrokers) > 0 {
		return errors.New("AUTH_ROTATION_BROKERS only applies to AUTH_PROFILE=kumi: an external issuer does not publish kagi.key.rotated")
	}
	return nil
}

// addKeyRotationWatcher drops the JWKS cache as soon as Kagi announces a rotation; without it, a new kid is fetched on first sight.
func addKeyRotationWatcher(a *app.App, brokers []string, keys rotation.Invalidator) error {
	if len(brokers) == 0 {
		return nil
	}
	watcher, err := rotation.NewWatcher(rotation.WatcherConfig{Brokers: brokers, Logger: a.Logger()}, keys)
	if err != nil {
		return fmt.Errorf("key rotation watcher: %w", err)
	}
	a.AddAPI(watcher)
	return nil
}

func newProducer(cfg Config) (*kgo.Client, error) {
	if len(cfg.KafkaBrokers) == 0 {
		return nil, errors.New("KAFKA_BROKERS is required to run the workers")
	}
	producer, err := relay.NewProducer(cfg.KafkaBrokers)
	if err != nil {
		return nil, fmt.Errorf("create kafka producer: %w", err)
	}
	return producer, nil
}

func addOutboxRelays(a *app.App, cfg Config, db *postgres.DB, producer relay.Producer) error {
	tenants, err := buildRegistry(cfg, cfg.Database.URL)
	if err != nil {
		return err
	}
	a.AddWorker(newRelaySupervisor(tenants, db, producer, cfg.TenantScanInterval, a.Logger()))
	return nil
}
