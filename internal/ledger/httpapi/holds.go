package httpapi

import (
	"context"
	"log/slog"
	"time"

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/kura/internal/ledger/command"
	"github.com/kumi-blocks/kura/internal/ledger/contract"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/kura/internal/platform/contractkit"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
	"github.com/kumi-blocks/libs/kumi-core/go/money"
)

type HoldCreator interface {
	Execute(ctx context.Context, in command.CreateHoldInput) (command.HoldOutput, error)
}

type HoldCommitter interface {
	Execute(ctx context.Context, in command.CommitHoldInput) (command.CommitHoldOutput, error)
}

type HoldCanceler interface {
	Execute(ctx context.Context, in command.CancelHoldInput) (command.HoldOutput, error)
}

type HoldRoutes struct {
	logger *slog.Logger
	create HoldCreator
	commit HoldCommitter
	cancel HoldCanceler
}

func NewHoldRoutes(logger *slog.Logger, create HoldCreator, commit HoldCommitter, cancel HoldCanceler) *HoldRoutes {
	return &HoldRoutes{logger: logger, create: create, commit: commit, cancel: cancel}
}

func (h *HoldRoutes) createHold(ctx context.Context, in *createHoldInput) (*holdReplayedOutput, error) {
	request, err := buildHoldRequest(in.Body)
	if err != nil {
		return nil, err
	}
	out, err := h.create.Execute(ctx, command.CreateHoldInput{IdempotencyKey: in.IdempotencyKey, Request: request})
	if err != nil {
		return nil, httpkit.MarkReplayedError(err, out.Replayed)
	}
	return &holdReplayedOutput{IdempotentReplayed: httpkit.MarkReplayed(out.Replayed), Body: contract.ToHold(out.Hold)}, nil
}

func (h *HoldRoutes) commitHold(ctx context.Context, in *commitHoldInput) (*commitHoldResultReplayedOutput, error) {
	body := in.Body
	posting, err := buildPosting(apitypes.CreateTransactionRequest{
		Accounts:     body.Accounts,
		Amount:       body.Amount,
		Description:  body.Description,
		ExternalID:   body.ExternalID,
		GroupID:      body.GroupID,
		Legs:         body.Legs,
		Metadata:     body.Metadata,
		RouteCode:    body.RouteCode,
		RouteVersion: body.RouteVersion,
	})
	if err != nil {
		return nil, err
	}
	out, err := h.commit.Execute(ctx, command.CommitHoldInput{IdempotencyKey: in.IdempotencyKey, HoldID: in.HoldID, Posting: posting})
	if err != nil {
		return nil, httpkit.MarkReplayedError(err, out.Replayed)
	}
	return &commitHoldResultReplayedOutput{
		IdempotentReplayed: httpkit.MarkReplayed(out.Replayed),
		Body:               contract.ToCommitHoldResult(out.Result.Hold, out.Result.Transaction),
	}, nil
}

func (h *HoldRoutes) cancelHold(ctx context.Context, in *cancelHoldInput) (*holdReplayedOutput, error) {
	out, err := h.cancel.Execute(ctx, command.CancelHoldInput{IdempotencyKey: in.IdempotencyKey, HoldID: in.HoldID})
	if err != nil {
		return nil, httpkit.MarkReplayedError(err, out.Replayed)
	}
	return &holdReplayedOutput{IdempotentReplayed: httpkit.MarkReplayed(out.Replayed), Body: contract.ToHold(out.Hold)}, nil
}

func buildHoldRequest(body apitypes.CreateHoldRequest) (domain.HoldRequest, error) {
	var problems httpkit.FieldErrors
	request := domain.HoldRequest{
		LedgerID:    contractkit.FromID(body.LedgerID),
		AccountID:   contractkit.FromID(body.AccountID),
		Asset:       money.Asset(body.Asset),
		BalanceKey:  domain.DefaultBalanceKey,
		ExternalID:  readOptional(body.ExternalID),
		Description: readOptional(body.Description),
		Metadata:    readMetadata(body.Metadata),
	}
	if body.BalanceKey != nil {
		request.BalanceKey = *body.BalanceKey
	}
	if body.ExpiresAt != nil {
		expiresAt := body.ExpiresAt.UTC().Truncate(time.Millisecond)
		request.ExpiresAt = &expiresAt
	}
	amount, overflow := parseAmount(&problems, "body.amount", body.Amount)
	request.Amount = amount
	if err := problems.ToError(); err != nil {
		return domain.HoldRequest{}, err
	}
	if overflow != nil {
		return domain.HoldRequest{}, overflow
	}
	return request, nil
}
