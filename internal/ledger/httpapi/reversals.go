package httpapi

import (
	"context"
	"log/slog"

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/kura/internal/ledger/command"
	"github.com/kumi-blocks/kura/internal/ledger/contract"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

type TransactionReverser interface {
	Execute(ctx context.Context, in command.ReverseTransactionInput) (command.CreateTransactionOutput, error)
}

type ReversalRoutes struct {
	logger  *slog.Logger
	reverse TransactionReverser
}

func NewReversalRoutes(logger *slog.Logger, reverse TransactionReverser) *ReversalRoutes {
	return &ReversalRoutes{logger: logger, reverse: reverse}
}

func (r *ReversalRoutes) reverseTransaction(ctx context.Context, in *reverseTransactionInput) (*transactionReplayedOutput, error) {
	request, err := buildReversalRequest(in.Body)
	if err != nil {
		return nil, err
	}
	request.TransactionID = in.TransactionID
	out, err := r.reverse.Execute(ctx, command.ReverseTransactionInput{IdempotencyKey: in.IdempotencyKey, Request: request})
	if err != nil {
		return nil, httpkit.MarkReplayedError(err, out.Replayed)
	}
	return &transactionReplayedOutput{IdempotentReplayed: httpkit.MarkReplayed(out.Replayed), Body: contract.ToTransaction(out.Transaction)}, nil
}

func buildReversalRequest(body apitypes.ReverseTransactionRequest) (domain.ReversalRequest, error) {
	request := domain.ReversalRequest{
		ExternalID:  readOptional(body.ExternalID),
		Description: readOptional(body.Description),
		Metadata:    readMetadata(body.Metadata),
	}
	if body.Legs == nil {
		return request, nil
	}
	legs := make([]apitypes.Leg, 0, len(*body.Legs))
	for _, leg := range *body.Legs {
		legs = append(legs, apitypes.Leg(leg))
	}
	var problems httpkit.FieldErrors
	parsed, overflow := buildLegList(&problems, legs)
	if err := problems.ToError(); err != nil {
		return domain.ReversalRequest{}, err
	}
	if overflow != nil {
		return domain.ReversalRequest{}, overflow
	}
	request.Legs = parsed
	return request, nil
}
