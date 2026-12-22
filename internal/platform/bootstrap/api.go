package bootstrap

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2/adapters/humago"
	"github.com/kumi-blocks/libs/kumi-auth/go/accessaudit"
	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-license/go/license"
	"github.com/kumi-blocks/libs/kumi-ratelimit/go/ratelimit"
	pgstore "github.com/kumi-blocks/libs/kumi-store/go/postgres"
	tenantregistry "github.com/kumi-blocks/libs/kumi-tenancy/go/registry"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"

	licensingapi "github.com/kumi-blocks/kura/internal/licensing/httpapi"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

const (
	productName    = "kura"
	auditExtension = "kiroku"
)

var readSpec = sync.OnceValues(func() ([]byte, error) {
	logger := slog.New(slog.DiscardHandler)
	routes := append(ListWriteRoutes(nil, exportOnly{}, logger), ListQueryRoutes(nil, exportOnly{}, logger)...)
	return httpkit.NewAPI(http.NewServeMux(), routes...).OpenAPI().YAML()
})

// ExportSpec is the OpenAPI document of every operation of both surfaces: the published contract, the drift gate and
// the route policy of each process read it.
func ExportSpec() ([]byte, error) {
	return readSpec()
}

type exportOnly struct{}

func (exportOnly) RequireActive(context.Context) error {
	return errs.New(errs.Internal, "the export API serves no request")
}

func (exportOnly) ReadStatus() license.Status { return license.Status{} }

// ListWriteRoutes are the modules of the write surface; gate refuses the administrative creations (ADR 04).
func ListWriteRoutes(db *pgstore.DB, gate httpkit.LicenseGate, logger *slog.Logger) []httpkit.Registrar {
	return []httpkit.Registrar{
		NewTransactionRoutes(db, logger),
		NewHoldRoutes(db, logger),
		NewReversalRoutes(db, logger),
		NewScheduledTransactionRoutes(db, logger),
		NewCatalogRoutes(db, gate, logger),
		NewHolderRoutes(db, logger),
		NewFeeRoutes(db, logger),
	}
}

// ListQueryRoutes are the modules of the query surface; status is the license getLicense shows (ADR 39).
func ListQueryRoutes(readDB *pgstore.DB, status licensingapi.StatusReader, logger *slog.Logger) []httpkit.Registrar {
	return []httpkit.Registrar{NewQueryRoutes(readDB, logger), licensingapi.NewLicenseRoutes(status, logger)}
}

type APIRouterConfig struct {
	Routes         []httpkit.Registrar
	Verifier       *auth.Verifier
	Proofs         *auth.ProofVerifier
	Resolver       tenancy.Resolver
	RateLimit      func(http.Handler) http.Handler
	AccessRecorder auth.AccessRecorder
	DocsMode       httpkit.DocsMode
	Logger         *slog.Logger
}

// NewAPIRouter serves the routes of this process's surfaces under the route policy of the whole generated spec.
func NewAPIRouter(cfg APIRouterConfig) (*http.ServeMux, error) {
	spec, err := ExportSpec()
	if err != nil {
		return nil, fmt.Errorf("export the OpenAPI document: %w", err)
	}
	return httpkit.NewRouter(httpkit.RouterConfig{
		Spec:           spec,
		Register:       func(mux humago.Mux) { httpkit.NewAPI(mux, cfg.Routes...) },
		Prefix:         httpkit.RoutePrefix,
		Scheme:         httpkit.SecurityScheme,
		MoneyScheme:    httpkit.DPoPScheme,
		Title:          httpkit.Title,
		Verifier:       cfg.Verifier,
		Proofs:         cfg.Proofs,
		Resolver:       cfg.Resolver,
		RateLimit:      cfg.RateLimit,
		DocsMode:       cfg.DocsMode,
		Logger:         cfg.Logger,
		AccessRecorder: cfg.AccessRecorder,
	})
}

// NewRateLimit is step 4 of the request chain (ADR 02): one bucket per tid:kura, every tenant at RATELIMIT_DEFAULT_*
// until the tenant record carries a rate; without a default rate nothing is limited.
func NewRateLimit(cfg ratelimit.Config, logger *slog.Logger) (func(http.Handler) http.Handler, func(), error) {
	if cfg.Product == "" {
		cfg.Product = productName
	}
	limiter, closeLimiter, err := ratelimit.NewLimiterFromConfig(cfg)
	if err != nil {
		return nil, nil, err
	}
	logger.Info("rate limiting requests", "backend", string(cfg.Backend), "default_rps", cfg.DefaultRPS, "default_burst", cfg.DefaultBurst)
	return ratelimit.NewMiddleware(limiter, cfg.Product, ratelimit.NewStaticPolicy(cfg.DefaultPolicy()), logger), closeLimiter, nil
}

// NewAccessRecorder records the denials and, by the policy of AUDIT_ACCESS_READS, the reads of the API (ADR 23). With
// kiroku the policy of each tenant comes from the returned watcher, which the app runs and waits for. With off there is
// no recorder: a Kura without Kiroku records nothing. A tenant that switched Kiroku off gives no record either, not even
// of a denial (ADR 41 section 4). The outbox does not look at the switch: the projection of Kura reads those topics.
func NewAccessRecorder(cfg Config, tenants *tenantregistry.Registry, logger *slog.Logger) (auth.AccessRecorder, *accessaudit.Watcher, error) {
	if cfg.AccessAudit.AccessReads == accessaudit.ModeOff || cfg.AccessAudit.AccessReads == "" {
		return nil, nil, nil
	}
	source, watcher, err := accessaudit.NewSource(cfg.AccessAudit, cfg.KafkaBrokers, logger)
	if err != nil {
		return nil, nil, fmt.Errorf("access audit: %w", err)
	}
	recorder, err := accessaudit.NewRecorder(accessaudit.RecorderConfig{
		Product: productName, Source: source, Logger: logger,
		Enabled: func(tenantID ids.UUID) bool { return tenants.Admits(tenantID, auditExtension, time.Now()) },
	})
	if err != nil {
		return nil, nil, fmt.Errorf("access audit: %w", err)
	}
	return recorder, watcher, nil
}
