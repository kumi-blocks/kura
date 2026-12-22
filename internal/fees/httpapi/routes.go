package httpapi

import (
	"log/slog"

	"github.com/kumi-blocks/kura/internal/fees/command"
	"github.com/kumi-blocks/kura/internal/fees/domain"
	"github.com/kumi-blocks/kura/internal/idempotency"
)

type FeeUseCases struct {
	PutFeePackage        *idempotency.Command[command.PutFeePackageInput, command.PutFeePackageOutput]
	DeactivateFeePackage *idempotency.Command[command.DeactivateFeePackageInput, domain.FeePackage]
}

type FeeRoutes struct {
	useCases FeeUseCases
	logger   *slog.Logger
}

func NewFeeRoutes(useCases FeeUseCases, logger *slog.Logger) *FeeRoutes {
	return &FeeRoutes{useCases: useCases, logger: logger}
}
