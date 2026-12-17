package bootstrap

import (
	"time"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-auth/go/revocation"
	"github.com/kumi-blocks/libs/kumi-license/go/license"
	"github.com/kumi-blocks/libs/kumi-ratelimit/go/ratelimit"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/hashira"
	tenantregistry "github.com/kumi-blocks/libs/kumi-tenancy/go/registry"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

type Config struct {
	KafkaBrokers []string `env:"KAFKA_BROKERS"`
	// KafkaGroupSuffix keeps a developer's local run out of the deployed service's consumer groups.
	KafkaGroupSuffix string   `env:"KAFKA_GROUP_SUFFIX"`
	APISurfaces      []string `env:"KURA_API_SURFACES" envDefault:"write"`
	Workers          []string `env:"KURA_WORKERS" envDefault:"relay"`
	Database         postgres.Config
	// ReadDatabaseURL points the read side elsewhere (a replica or another cluster); empty means DATABASE_URL.
	ReadDatabaseURL string `env:"READ_DATABASE_URL"`
	Tenancy         tenancy.Config
	Hashira         hashira.Config
	// Registry is the tenant registry that admits request tenants (TENANCY_FEED); off while it is empty.
	Registry  tenantregistry.Config
	Auth      auth.Config
	RateLimit ratelimit.Config
	License   license.Config
	// APIDocsMode is protected (token required), public or off.
	APIDocsMode string `env:"API_DOCS_MODE" envDefault:"protected"`
	// Revocation is the kagi.access.v1 watcher; its brokers default to KAFKA_BROKERS, and the API does not start without either.
	Revocation revocation.Config
	// AuthRotationBrokers turns on the kagi.key.v1 watcher that drops the JWKS cache on a key rotation.
	AuthRotationBrokers []string `env:"AUTH_ROTATION_BROKERS"`
	// PartitionsDatabaseURL is a role that can create tables in the tenant schemas, used only by the partitions worker.
	PartitionsDatabaseURL  string        `env:"KURA_PARTITIONS_DATABASE_URL"`
	PartitionHorizonMonths int           `env:"KURA_PARTITION_HORIZON_MONTHS" envDefault:"6"`
	PartitionInterval      time.Duration `env:"KURA_PARTITION_INTERVAL" envDefault:"24h"`
	// TenantScanInterval is how often the relay looks for tenants provisioned since it started.
	TenantScanInterval time.Duration `env:"KURA_TENANT_SCAN_INTERVAL" envDefault:"5s"`
	// ProvisionerDatabaseURL is an admin role that creates tenant schemas, used only by the provisioner worker.
	ProvisionerDatabaseURL string `env:"KURA_PROVISIONER_DATABASE_URL"`
	AppRole                string `env:"DATABASE_APP_ROLE" envDefault:"kura_app"`
	// JobsRole is the role the provisioner grants besides AppRole: the one of KURA_JOBS_DATABASE_URL.
	JobsRole string `env:"DATABASE_JOBS_ROLE"`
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
