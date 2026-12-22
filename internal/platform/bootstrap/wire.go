package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-auth/go/revocation"
	"github.com/kumi-blocks/libs/kumi-auth/go/rotation"
	"github.com/kumi-blocks/libs/kumi-events/go/relay"
	"github.com/kumi-blocks/libs/kumi-license/go/license"
	"github.com/kumi-blocks/libs/kumi-runtime/go/app"
	"github.com/kumi-blocks/libs/kumi-runtime/go/config"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
	tenantregistry "github.com/kumi-blocks/libs/kumi-tenancy/go/registry"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/kumi-blocks/kura/internal/platform/httpkit"
	"github.com/kumi-blocks/kura/internal/platform/migrate"
)

const (
	serviceName   = "core-kura"
	eventSource   = "/kura"
	relayInterval = time.Second
)

type RunOption func(*runOptions)

type runOptions struct {
	licenseVerifier *license.Verifier
}

// WithLicenseVerifier trusts the keys of verifier instead of the embedded ones; tests sign their own licenses.
func WithLicenseVerifier(verifier *license.Verifier) RunOption {
	return func(o *runOptions) { o.licenseVerifier = verifier }
}

func Run(ctx context.Context, version string, opts ...RunOption) error {
	var options runOptions
	for _, opt := range opts {
		opt(&options)
	}
	a, err := app.New(ctx, app.Options{ServiceName: serviceName, Version: version})
	if err != nil {
		return err
	}
	cfg, err := config.Load[Config]()
	if err != nil {
		return err
	}
	if err = migrate.ValidateSchema(cfg.Schema); err != nil {
		return err
	}
	sel, err := parseSelection(cfg, a.RunMode().RunsAPI(), a.RunMode().RunsWorker())
	if err != nil {
		return err
	}
	checker, err := NewLicenseChecker(cfg.License, options.licenseVerifier, a.Logger())
	if err != nil {
		return err
	}
	if err = addLicenseCheck(a, cfg.License, checker); err != nil {
		return err
	}
	tenants, err := addTenantRegistry(a, cfg, checker)
	if err != nil {
		return err
	}
	dbs, err := openDatabases(ctx, a, cfg, sel.usesWriteDB(), sel.usesReadDB())
	if err != nil {
		return err
	}
	if sel.usesJobsDB() {
		if err = dbs.openJobs(ctx, a, cfg); err != nil {
			dbs.close()
			return err
		}
	}
	defer dbs.close()
	closeComponents, err := addComponents(a, cfg, tenants, dbs, sel, checker)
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
	return (s.api && s.surfaces.Write) || (s.worker && s.workers.Relay)
}

func (s selection) usesJobsDB() bool {
	return s.worker && (s.workers.Holds || s.workers.Scheduler || s.workers.Closing)
}

func (s selection) usesReadDB() bool {
	return (s.api && s.surfaces.Query) || (s.worker && s.workers.Projector)
}

func parseSelection(cfg Config, api, worker bool) (selection, error) {
	surfaces, workers, err := parseSelectors(cfg)
	return selection{api: api, worker: worker, surfaces: surfaces, workers: workers}, err
}

func addComponents(a *app.App, cfg Config, tenants tenantSource, dbs databases, sel selection, checker *license.Checker) (func(), error) {
	closeAPI := func() {}
	if sel.api {
		closer, err := addAPI(a, cfg, tenants.Registry, dbs, sel.surfaces, checker)
		if err != nil {
			return nil, err
		}
		closeAPI = closer
	}
	if !sel.worker {
		return closeAPI, nil
	}
	closeWorkers, err := addWorkers(a, cfg, tenants, dbs, sel.workers)
	if err != nil {
		closeAPI()
		return nil, err
	}
	return func() {
		closeWorkers()
		closeAPI()
	}, nil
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
	jobs  *postgres.DB
	pools []*pgxpool.Pool
}

// openJobs opens the pool of the workers that go through every tenant, on a role of its own (ADR 07).
func (d *databases) openJobs(ctx context.Context, a *app.App, cfg Config) error {
	if cfg.JobsDatabaseURL == "" {
		return errors.New("KURA_JOBS_DATABASE_URL is required to run the holds, scheduler and closing workers")
	}
	if cfg.JobsDatabaseURL == cfg.Database.URL {
		return errors.New("KURA_JOBS_DATABASE_URL must use a role of its own, not the one of DATABASE_URL")
	}
	jobsCfg := cfg.Database
	jobsCfg.URL = cfg.JobsDatabaseURL
	pool, err := postgres.NewPool(ctx, jobsCfg)
	if err != nil {
		return err
	}
	d.pools = append(d.pools, pool)
	a.AddReadinessCheck("postgres-jobs", postgres.NewReadinessCheck(pool))
	d.jobs = postgres.NewDB(pool, postgres.WithSchema(cfg.Schema, "ledger", "catalog", holdersSchemaSuffix))
	return nil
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
		dbs.write = postgres.NewDB(pool, postgres.WithSchema(cfg.Schema, "ledger", "catalog", holdersSchemaSuffix))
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
	dbs.read = postgres.NewDB(readPool, postgres.WithSchema(cfg.Schema, readSchemaSuffix))
	return dbs, nil
}

func sharesWritePool(cfg Config) bool {
	return cfg.ReadDatabaseURL == "" || cfg.ReadDatabaseURL == cfg.Database.URL
}

func addAPI(a *app.App, cfg Config, tenants *tenantregistry.Registry, dbs databases, surfaces Surfaces, checker *license.Checker) (func(), error) {
	docsMode, err := httpkit.ParseDocsMode(cfg.APIDocsMode)
	if err != nil {
		return nil, err
	}
	revocations, err := addRevocationWatcher(a, cfg)
	if err != nil {
		return nil, err
	}
	gate, err := tenantregistry.NewGate(tenants, tenantProduct)
	if err != nil {
		return nil, err
	}
	verifier, keys, err := BuildVerifier(cfg.Auth, a.Logger(), auth.WithRevocations(revocations))
	if err != nil {
		return nil, err
	}
	if err = addKeyRotationWatcher(a, cfg.AuthRotationBrokers, keys); err != nil {
		return nil, err
	}
	var routes []httpkit.Registrar
	if surfaces.Write {
		routes = append(routes, ListWriteRoutes(dbs.write, checker, a.Logger())...)
	}
	if surfaces.Query {
		routes = append(routes, ListQueryRoutes(dbs.read, checker, a.Logger())...)
	}
	proofs, err := auth.NewProofVerifier(cfg.Auth.ReadProofConfig())
	if err != nil {
		return nil, fmt.Errorf("dpop proofs: %w", err)
	}
	accessRecorder, err := addAccessRecorder(a, cfg, tenants)
	if err != nil {
		return nil, err
	}
	rateLimit, closeLimiter, err := NewRateLimit(cfg.RateLimit, a.Logger())
	if err != nil {
		return nil, err
	}
	router, err := NewAPIRouter(APIRouterConfig{
		Routes: routes, Verifier: verifier, Proofs: proofs, Resolver: gate, RateLimit: rateLimit, AccessRecorder: accessRecorder,
		DocsMode: docsMode, Logger: a.Logger(),
	})
	if err != nil {
		closeLimiter()
		return nil, err
	}
	a.AddHTTPAPI("http-api", router)
	return closeLimiter, nil
}

func addWorkers(a *app.App, cfg Config, tenants tenantSource, dbs databases, workers Workers) (func(), error) {
	if (workers.Relay || workers.Projector) && len(cfg.KafkaBrokers) == 0 {
		return nil, errors.New("KAFKA_BROKERS is required to run the relay and projector workers")
	}
	if err := addDatabaseWorkers(a, cfg, tenants, dbs, workers); err != nil {
		return nil, err
	}
	closeAll := func() {}
	if workers.Relay {
		producer, err := newProducer(cfg)
		if err != nil {
			return nil, err
		}
		closeAll = producer.Close
		a.AddWorker(newRelaySupervisor(tenants, dbs.write, producer, cfg.TenantScanInterval, a.Logger()))
	}
	if workers.Projector {
		projector, err := NewProjectorConsumer(dbs.read, cfg.KafkaBrokers, cfg.KafkaGroupSuffix, tenancy.IDResolver{}, a.Logger())
		if err != nil {
			closeAll()
			return nil, err
		}
		a.AddWorker(projector)
	}
	return closeAll, nil
}

// addDatabaseWorkers adds the workers that only talk to Postgres.
func addDatabaseWorkers(a *app.App, cfg Config, tenants tenantSource, dbs databases, workers Workers) error {
	if workers.Partitions {
		if err := addPartitionMaintainer(a, cfg); err != nil {
			return err
		}
	}
	if workers.Holds {
		if err := addHoldExpiry(a, cfg, tenants, dbs.jobs); err != nil {
			return err
		}
		addIdempotencyPurge(a, cfg, tenants, dbs.jobs)
	}
	if workers.Scheduler {
		if err := addScheduler(a, cfg, tenants, dbs.jobs); err != nil {
			return err
		}
	}
	if workers.Closing {
		if err := addDailyCloses(a, cfg, tenants, dbs.jobs); err != nil {
			return err
		}
	}
	return nil
}

// BuildVerifier validates Kumi access tokens against the configured issuer.
func BuildVerifier(cfg auth.Config, logger *slog.Logger, opts ...auth.VerifierOption) (*auth.Verifier, *auth.RemoteKeySet, error) {
	if err := cfg.Validate(); err != nil {
		return nil, nil, fmt.Errorf("token validation: %w", err)
	}
	keys := auth.NewRemoteKeySet(cfg.JWKSURL, auth.WithRefresh(cfg.JWKSRefreshEvery, cfg.JWKSMinRefreshWait))
	verifier, err := auth.NewVerifier(keys, cfg.Issuer, cfg.Audience, cfg.Leeway, opts...)
	if err != nil {
		return nil, nil, fmt.Errorf("token validation: %w", err)
	}
	logger.Info("validating tokens against jwks", "jwks_url", cfg.JWKSURL, "issuer", cfg.Issuer, "audience", cfg.Audience)
	return verifier, keys, nil
}

// addRevocationWatcher reads kagi.access.v1 from now minus the lookback and holds /readyz until it has caught up,
// so a new replica takes no traffic before it knows the revocations a still valid token may hit (ADR 03, D2).
func addRevocationWatcher(a *app.App, cfg Config) (*revocation.Registry, error) {
	brokers := cfg.Revocation.Brokers
	if len(brokers) == 0 {
		brokers = cfg.KafkaBrokers
	}
	if len(brokers) == 0 {
		return nil, errors.New("AUTH_REVOCATION_BROKERS or KAFKA_BROKERS is required to read access revocations")
	}
	revocations := revocation.NewRegistry(cfg.Revocation.Lookback)
	watcher, err := revocation.NewWatcher(revocation.WatcherConfig{
		Brokers:  brokers,
		Topic:    cfg.Revocation.Topic,
		Lookback: cfg.Revocation.Lookback,
		Logger:   a.Logger(),
	}, revocations)
	if err != nil {
		return nil, fmt.Errorf("access revocation watcher: %w", err)
	}
	a.AddAPI(watcher)
	a.AddReadinessCheck("access-revocations", watcher.Ready)
	return revocations, nil
}

// addAccessRecorder holds /readyz, with AUDIT_ACCESS_READS=kiroku, until the audit settings of every tenant are read.
func addAccessRecorder(a *app.App, cfg Config, tenants *tenantregistry.Registry) (auth.AccessRecorder, error) {
	recorder, watcher, err := NewAccessRecorder(cfg, tenants, a.Logger())
	if err != nil {
		return nil, err
	}
	if watcher != nil {
		a.AddAPI(watcher)
		a.AddReadinessCheck("audit-settings", watcher.Ready)
	}
	return recorder, nil
}

// addKeyRotationWatcher refreshes the JWKS as soon as Kagi announces a rotation; without it, a new kid is fetched on first sight.
func addKeyRotationWatcher(a *app.App, brokers []string, keys rotation.Refresher) error {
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
