// Package provision prepares a new tenant in Kura when Hashira asks (ADR-0012): the same migrations
// as `core-kura migrate up`, the registry mark that the relay and partition workers read, and the
// partitions of the current horizon.
package provision

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/provisioning"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	tenantsrest "github.com/kumi-blocks/libs/kumi-hashira-client/go/tenants/v1/rest"

	"github.com/kumi-blocks/kura/internal/platform/migrate"
	"github.com/kumi-blocks/kura/internal/platform/partition"
	"github.com/kumi-blocks/kura/internal/platform/registry"
	"github.com/kumi-blocks/kura/migrations"
)

var _ provisioning.Provisioner = (*Provisioner)(nil)

type Options struct {
	DatabaseURL   string
	AppRole       string
	JobsRole      string
	HorizonMonths int
}

type Provisioner struct {
	logger *slog.Logger
	opts   Options
	config *pgx.ConnConfig
}

func New(logger *slog.Logger, opts Options) (*Provisioner, error) {
	config, err := pgx.ParseConfig(opts.DatabaseURL)
	if err != nil {
		return nil, fmt.Errorf("provision: parse database url: %w", err)
	}
	return &Provisioner{logger: logger, opts: opts, config: config}, nil
}

func (p *Provisioner) Provision(ctx context.Context, tenant tenancy.Tenant, _ tenantsrest.BlockPlacement) ([]provisioning.Step, error) {
	migrator, err := migrate.New(p.logger, migrate.Options{
		DatabaseURL:  p.opts.DatabaseURL,
		AppRole:      p.opts.AppRole,
		JobsRole:     p.opts.JobsRole,
		Source:       migrations.FS,
		GoMigrations: migrations.Go,
		BaseSchemas:  []string{tenant.Resources.Schema},
	})
	if err != nil {
		return nil, &provisioning.StepError{Step: provisioning.StepSchema, Err: err}
	}
	if err := p.checkOwner(ctx, tenant); err != nil {
		return nil, &provisioning.StepError{Step: provisioning.StepSchema, Err: err}
	}
	if err := migrator.Up(ctx); err != nil {
		return nil, &provisioning.StepError{Step: provisioning.StepMigrations, Err: err}
	}
	done := make([]provisioning.Step, 0, 4)
	done = append(done, provisioning.StepSchema, provisioning.StepMigrations, provisioning.StepRLS)
	if err := p.ensurePartitions(ctx, tenant); err != nil {
		return done, &provisioning.StepError{Step: provisioning.StepMigrations, Err: err}
	}
	if err := p.mark(ctx, tenant); err != nil {
		return done, &provisioning.StepError{Step: provisioning.StepMigrations, Err: err}
	}
	return append(done, provisioning.StepTopics), nil
}

// UpgradeProvisioned brings every tenant marked in the database to the latest migration. The worker runs it on
// start, so a tenant the previous version provisioned during a deploy, after the migrate job listed the
// tenants, is not left on an old version.
func (p *Provisioner) UpgradeProvisioned(ctx context.Context) error {
	migrator, err := migrate.New(p.logger, migrate.Options{
		DatabaseURL:        p.opts.DatabaseURL,
		AppRole:            p.opts.AppRole,
		JobsRole:           p.opts.JobsRole,
		Source:             migrations.FS,
		GoMigrations:       migrations.Go,
		IncludeProvisioned: true,
	})
	if err != nil {
		return err
	}
	return migrator.Up(ctx)
}

func (p *Provisioner) checkOwner(ctx context.Context, tenant tenancy.Tenant) error {
	conn, err := pgx.ConnectConfig(ctx, p.config.Copy())
	if err != nil {
		return fmt.Errorf("connect database: %w", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	marks, err := registry.ReadMarks(ctx, conn)
	if err != nil {
		return err
	}
	for _, marked := range marks {
		if marked.Resources.Schema == tenant.Resources.Schema && marked.ID != tenant.ID {
			return fmt.Errorf("schema %s already belongs to another tenant", tenant.Resources.Schema)
		}
	}
	return nil
}

func (p *Provisioner) ensurePartitions(ctx context.Context, tenant tenancy.Tenant) error {
	maintainer, err := partition.New(p.logger, partition.Options{DatabaseURL: p.opts.DatabaseURL, Tenants: []tenancy.Tenant{tenant}, HorizonMonths: p.opts.HorizonMonths})
	if err != nil {
		return err
	}
	_, err = maintainer.Ensure(ctx)
	return err
}

func (p *Provisioner) mark(ctx context.Context, tenant tenancy.Tenant) error {
	conn, err := pgx.ConnectConfig(ctx, p.config.Copy())
	if err != nil {
		return fmt.Errorf("connect database: %w", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	return registry.Mark(ctx, conn, tenant)
}
