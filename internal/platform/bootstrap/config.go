package bootstrap

import (
	"time"

	"github.com/kumi-blocks/libs/kumi-auth/go/accessaudit"
	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-auth/go/revocation"
	"github.com/kumi-blocks/libs/kumi-license/go/license"
	"github.com/kumi-blocks/libs/kumi-ratelimit/go/ratelimit"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
	tenantregistry "github.com/kumi-blocks/libs/kumi-tenancy/go/registry"
)

type Config struct {
	KafkaBrokers []string `env:"KAFKA_BROKERS"`
	// KafkaGroupSuffix keeps a developer's local run out of the deployed service's consumer groups.
	KafkaGroupSuffix string   `env:"KAFKA_GROUP_SUFFIX"`
	APISurfaces      []string `env:"KURA_API_SURFACES" envDefault:"write"`
	Workers          []string `env:"KURA_WORKERS" envDefault:"relay"`
	Database         postgres.Config
	// Schema is the base of the product's schemas (<schema>_ledger, ...): every tenant shares them and row level
	// security keeps them apart (ADR 21).
	Schema string `env:"DATABASE_SCHEMA" envDefault:"kura"`
	// ReadDatabaseURL points the read side elsewhere (a replica or another cluster); empty means DATABASE_URL.
	ReadDatabaseURL string `env:"READ_DATABASE_URL"`
	// Registry is the tenant registry (TENANCY_FEED, required): it admits request tenants and lists the tenants the
	// workers go through.
	Registry  tenantregistry.Config
	Auth      auth.Config
	RateLimit ratelimit.Config
	License   license.Config
	// APIDocsMode is protected (token required), public or off.
	APIDocsMode string `env:"API_DOCS_MODE" envDefault:"protected"`
	// Revocation is the kagi.access.v1 watcher; its brokers default to KAFKA_BROKERS, and the API does not start without either.
	Revocation revocation.Config
	// AccessAudit is where the read policy of the access records comes from (AUDIT_ACCESS_READS, ADR 23); kiroku reads
	// it from KAFKA_BROKERS.
	AccessAudit accessaudit.Config
	// AuthRotationBrokers turns on the kagi.key.v1 watcher that drops the JWKS cache on a key rotation.
	AuthRotationBrokers []string `env:"AUTH_ROTATION_BROKERS"`
	// PartitionsDatabaseURL is a role that can create tables in the product's schemas, used only by the partitions worker.
	PartitionsDatabaseURL  string        `env:"KURA_PARTITIONS_DATABASE_URL"`
	PartitionHorizonMonths int           `env:"KURA_PARTITION_HORIZON_MONTHS" envDefault:"6"`
	PartitionInterval      time.Duration `env:"KURA_PARTITION_INTERVAL" envDefault:"24h"`
	// TenantScanInterval is how often the workers that go through every tenant look for tenants the registry got
	// since they started.
	TenantScanInterval time.Duration `env:"KURA_TENANT_SCAN_INTERVAL" envDefault:"5s"`
	// JobsDatabaseURL is the role of the workers that go through every tenant (holds, scheduler, closing). It is
	// required for them and is never the API's role: RLS holds it to one tenant per transaction like the API.
	JobsDatabaseURL string `env:"KURA_JOBS_DATABASE_URL"`
	// HoldExpiryInterval is how often the holds worker looks for pending holds past their deadline in each tenant.
	HoldExpiryInterval time.Duration `env:"KURA_HOLD_EXPIRY_INTERVAL" envDefault:"5s"`
	// HoldExpiryBatch caps the holds one tenant expires per tick, so one tenant does not hold the loop.
	HoldExpiryBatch int `env:"KURA_HOLD_EXPIRY_BATCH" envDefault:"500"`
	// SchedulerInterval is how often the scheduler worker looks for due scheduled transactions in each tenant.
	SchedulerInterval time.Duration `env:"KURA_SCHEDULER_INTERVAL" envDefault:"5s"`
	// SchedulerBatch caps the scheduled transactions one tenant posts per tick, so one tenant does not hold the loop.
	SchedulerBatch int `env:"KURA_SCHEDULER_BATCH" envDefault:"500"`
	// ClosingInterval is how often the closing worker looks for days to close in each tenant.
	ClosingInterval time.Duration `env:"KURA_CLOSING_INTERVAL" envDefault:"1m"`
	// ClosingDelay is how long after a day ends the worker waits to close it, so transactions stamped before
	// midnight and committed after it are in.
	ClosingDelay time.Duration `env:"KURA_CLOSING_DELAY" envDefault:"5m"`
	// ClosingTimeout bounds each statement of the close of one day.
	ClosingTimeout time.Duration `env:"KURA_CLOSING_TIMEOUT" envDefault:"5m"`
}
