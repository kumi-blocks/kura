package httpapi

import (
	"context"
	"log/slog"
	"time"

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/kura/internal/ledger/command"
	"github.com/kumi-blocks/kura/internal/ledger/contract"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

type ScheduledTransactionCreator interface {
	Execute(ctx context.Context, in command.CreateScheduledTransactionInput) (command.ScheduledTransactionOutput, error)
}

type ScheduledTransactionCanceler interface {
	Execute(ctx context.Context, in command.CancelScheduledTransactionInput) (command.ScheduledTransactionOutput, error)
}

type ScheduledTransactionRoutes struct {
	logger *slog.Logger
	create ScheduledTransactionCreator
	cancel ScheduledTransactionCanceler
}

func NewScheduledTransactionRoutes(logger *slog.Logger, create ScheduledTransactionCreator, cancel ScheduledTransactionCanceler) *ScheduledTransactionRoutes {
	return &ScheduledTransactionRoutes{logger: logger, create: create, cancel: cancel}
}

func (s *ScheduledTransactionRoutes) createScheduledTransaction(ctx context.Context, in *createScheduledTransactionInput) (*scheduledTransactionReplayedOutput, error) {
	body := in.Body
	posting, err := buildPosting(apitypes.CreateTransactionRequest{
		Accounts:     body.Accounts,
		Amount:       body.Amount,
		Description:  body.Description,
		ExternalID:   body.ExternalID,
		GroupID:      body.GroupID,
		LedgerID:     body.LedgerID,
		Legs:         body.Legs,
		Metadata:     body.Metadata,
		RouteCode:    body.RouteCode,
		RouteVersion: body.RouteVersion,
	})
	if err != nil {
		return nil, err
	}
	out, err := s.create.Execute(ctx, command.CreateScheduledTransactionInput{
		IdempotencyKey: in.IdempotencyKey,
		ExecuteAt:      body.ExecuteAt.UTC().Truncate(time.Millisecond),
		Posting:        posting,
	})
	return s.buildOutput(out, err)
}

func (s *ScheduledTransactionRoutes) cancelScheduledTransaction(ctx context.Context, in *cancelScheduledTransactionInput) (*scheduledTransactionReplayedOutput, error) {
	out, err := s.cancel.Execute(ctx, command.CancelScheduledTransactionInput{IdempotencyKey: in.IdempotencyKey, ScheduledTransactionID: in.ScheduledTransactionID})
	return s.buildOutput(out, err)
}

func (s *ScheduledTransactionRoutes) buildOutput(out command.ScheduledTransactionOutput, err error) (*scheduledTransactionReplayedOutput, error) {
	if err != nil {
		return nil, httpkit.MarkReplayedError(err, out.Replayed)
	}
	return &scheduledTransactionReplayedOutput{
		IdempotentReplayed: httpkit.MarkReplayed(out.Replayed),
		Body:               contract.ToScheduledTransaction(out.ScheduledTransaction),
	}, nil
}
