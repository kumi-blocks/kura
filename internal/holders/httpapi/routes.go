package httpapi

import (
	"log/slog"

	"github.com/kumi-blocks/kura/internal/holders/command"
)

type HolderUseCases struct {
	CreateHolder *command.IdempotentHolderWrite[command.CreateHolderInput]
	UpdateHolder *command.IdempotentHolderWrite[command.UpdateHolderInput]
}

type HolderRoutes struct {
	useCases HolderUseCases
	logger   *slog.Logger
}

func NewHolderRoutes(useCases HolderUseCases, logger *slog.Logger) *HolderRoutes {
	return &HolderRoutes{useCases: useCases, logger: logger}
}
