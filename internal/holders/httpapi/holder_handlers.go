package httpapi

import (
	"context"

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/kura/internal/holders/command"
	"github.com/kumi-blocks/kura/internal/holders/contract"
	"github.com/kumi-blocks/kura/internal/holders/domain"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

func (h *HolderRoutes) createHolder(ctx context.Context, in *createHolderInput) (*holderOutput, error) {
	document, err := domain.ParseDocument(in.Body.Document, domain.HolderType(in.Body.Type))
	if err != nil {
		var problems httpkit.FieldErrors
		problems.Add("body.document", err.Error())
		return nil, problems.ToError()
	}
	holder, replayed, err := h.useCases.CreateHolder.Execute(ctx, in.IdempotencyKey, command.CreateHolderInput{
		Document: document, Type: domain.HolderType(in.Body.Type), Name: in.Body.Name, Metadata: readMetadata(in.Body.Metadata),
	})
	if err != nil {
		return nil, httpkit.MarkReplayedError(err, replayed)
	}
	return &holderOutput{IdempotentReplayed: httpkit.MarkReplayed(replayed), Body: contract.ToHolder(holder)}, nil
}

func (h *HolderRoutes) updateHolder(ctx context.Context, in *updateHolderInput) (*holderOutput, error) {
	changes := domain.HolderChanges{Name: in.Body.Name, Metadata: readMetadata(in.Body.Metadata)}
	if in.Body.Status != nil {
		status := domain.HolderStatus(*in.Body.Status)
		changes.Status = &status
	}
	holder, replayed, err := h.useCases.UpdateHolder.Execute(ctx, in.IdempotencyKey, command.UpdateHolderInput{HolderID: in.HolderID, Changes: changes})
	if err != nil {
		return nil, httpkit.MarkReplayedError(err, replayed)
	}
	return &holderOutput{IdempotentReplayed: httpkit.MarkReplayed(replayed), Body: contract.ToHolder(holder)}, nil
}

func readMetadata(metadata *apitypes.Metadata) map[string]string {
	if metadata == nil {
		return nil
	}
	return *metadata
}
