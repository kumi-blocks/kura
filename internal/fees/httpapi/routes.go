package httpapi

import (
	"log/slog"

	"github.com/kumi-blocks/kura/internal/fees/command"
)

type FeeUseCases struct {
	PutFeePackage        *command.PutFeePackage
	DeactivateFeePackage *command.DeactivateFeePackage
}

type FeeRoutes struct {
	useCases FeeUseCases
	logger   *slog.Logger
}

func NewFeeRoutes(useCases FeeUseCases, logger *slog.Logger) *FeeRoutes {
	return &FeeRoutes{useCases: useCases, logger: logger}
}
