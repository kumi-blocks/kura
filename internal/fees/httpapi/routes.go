package httpapi

import (
	"context"
	"log/slog"
	"net/http"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-labs/kumi-core/go/errs"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"

	"github.com/kumi-labs/core-kura/internal/fees/command"
	"github.com/kumi-labs/core-kura/internal/fees/query"
	"github.com/kumi-labs/core-kura/internal/platform/httpkit"
)

var feeTracer = otel.Tracer("github.com/kumi-labs/core-kura/internal/fees/httpapi")

type FeeUseCases struct {
	PutFeePackage        *command.PutFeePackage
	DeactivateFeePackage *command.DeactivateFeePackage
	GetFeePackage        *query.GetFeePackage
}

type FeeRoutes struct {
	useCases FeeUseCases
	logger   *slog.Logger
}

func NewFeeRoutes(useCases FeeUseCases, logger *slog.Logger) *FeeRoutes {
	return &FeeRoutes{useCases: useCases, logger: logger}
}

func (f *FeeRoutes) GetFeePackage(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.RouteCodePath, _ ledgerrest.GetFeePackageParams) {
	f.serve(w, r, "get_fee_package", f.getFeePackage)
}

func (f *FeeRoutes) PutFeePackage(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.RouteCodePath, _ ledgerrest.PutFeePackageParams) {
	f.serve(w, r, "put_fee_package", f.putFeePackage)
}

func (f *FeeRoutes) DeactivateFeePackage(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.RouteCodePath, _ ledgerrest.DeactivateFeePackageParams) {
	f.serve(w, r, "deactivate_fee_package", f.deactivateFeePackage)
}

func (f *FeeRoutes) GetFeePackageVersion(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.RouteCodePath, _ ledgerrest.FeeVersionPath) {
	f.serve(w, r, "get_fee_package_version", f.getFeePackageVersion)
}

func (f *FeeRoutes) serve(w http.ResponseWriter, r *http.Request, useCase string, fn func(w http.ResponseWriter, r *http.Request) error) {
	ctx, span := feeTracer.Start(r.Context(), "handler."+useCase, trace.WithSpanKind(trace.SpanKindServer))
	defer span.End()
	r = r.WithContext(ctx)
	err := httpkit.CheckQueryValues(r.URL.Query())
	if err == nil {
		err = fn(w, r)
	}
	if err != nil {
		if errs.HasCode(err, errs.Conflict) && r.Method == http.MethodGet {
			w.Header().Set("Retry-After", "1")
		}
		httpkit.WriteError(w, r, f.logger, err)
	}
}

func (f *FeeRoutes) respond(ctx context.Context, w http.ResponseWriter, status int, body any) error {
	if err := httpkit.WriteJSON(w, status, body); err != nil {
		f.logger.WarnContext(ctx, "write response failed", "error", err)
	}
	return nil
}
