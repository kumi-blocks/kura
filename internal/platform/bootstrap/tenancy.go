package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/kumi-blocks/libs/kumi-license/go/license"
	"github.com/kumi-blocks/libs/kumi-runtime/go/app"
	tenantregistry "github.com/kumi-blocks/libs/kumi-tenancy/go/registry"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

const tenantProduct = "kura"

// buildTenantRegistry loads the tenant registry from TENANCY_FEED, the only source of tenants (ADR 13, ADR 21). A tenants
// file must be the one the license was issued with: another one stops the start, and on a reload the last good registry
// stays (ADR 39 section 2).
func buildTenantRegistry(cfg Config, checker *license.Checker, logger *slog.Logger) (*tenantregistry.Registry, tenantregistry.Feed, error) {
	if err := checker.RequireRegistryMode(cfg.Registry.Feed == tenantregistry.FeedFile); err != nil {
		return nil, nil, err
	}
	reg := tenantregistry.New()
	feed, err := tenantregistry.NewFeed(cfg.Registry, reg, cfg.KafkaBrokers, logger, tenantregistry.WithFileVerifier(checker.VerifyRegistry))
	if err != nil {
		return nil, nil, err
	}
	logger.Info("reading tenants from the tenant registry", "feed", cfg.Registry.Feed, "product", tenantProduct)
	return reg, feed, nil
}

// tenantSource is the tenant registry and the feed that fills it.
type tenantSource struct {
	*tenantregistry.Registry
	feed tenantregistry.Feed
}

// addTenantRegistry runs the feed once per process: the API admits request tenants by the registry and the workers
// list every tenant from it, so /readyz waits for its first load either way.
func addTenantRegistry(a *app.App, cfg Config, checker *license.Checker) (tenantSource, error) {
	reg, feed, err := buildTenantRegistry(cfg, checker, a.Logger())
	if err != nil {
		return tenantSource{}, err
	}
	if a.RunMode().RunsAPI() {
		a.AddAPI(feed)
	} else {
		a.AddWorker(feed)
	}
	a.AddReadinessCheck("tenant-registry", feed.Ready)
	return tenantSource{Registry: reg, feed: feed}, nil
}

// PostingAdmission holds a job that moves money to the Gate that admits the requests, so the job never does what the
// API would refuse (ADR 21). The last known state decides, however old it is (ADR 09 section 4.5). A tenant the
// registry does not hold, or not yet, is not a refusal: the job waits.
type PostingAdmission struct {
	tenants *tenantregistry.Registry
	gate    *tenantregistry.Gate
	ready   func(context.Context) error
}

func NewPostingAdmission(tenants *tenantregistry.Registry, ready func(context.Context) error) (*PostingAdmission, error) {
	gate, err := tenantregistry.NewGate(tenants, tenantProduct)
	if err != nil {
		return nil, err
	}
	return &PostingAdmission{tenants: tenants, gate: gate, ready: ready}, nil
}

func (p *PostingAdmission) AdmitPosting(ctx context.Context) error {
	tenant, ok := tenancy.FromContext(ctx)
	if !ok {
		return errors.New("posting admission: no tenant in the context")
	}
	if err := p.ready(ctx); err != nil {
		return fmt.Errorf("posting admission: %w", err)
	}
	if _, known := p.tenants.Lookup(tenant.ID); !known {
		return fmt.Errorf("posting admission: tenant %s is not in the registry", tenant.ID)
	}
	_, err := p.gate.Resolve(ctx, tenant.ID)
	return err
}
