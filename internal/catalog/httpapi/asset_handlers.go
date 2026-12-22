package httpapi

import (
	"context"

	"github.com/kumi-blocks/kura/internal/catalog/command"
	"github.com/kumi-blocks/kura/internal/catalog/contract"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

func (c *CatalogRoutes) createAsset(ctx context.Context, in *createAssetInput) (*assetOutput, error) {
	asset, replayed, err := c.useCases.CreateAsset.Execute(ctx, in.IdempotencyKey, command.CreateAssetInput{
		Code: in.Body.Code, Name: in.Body.Name, Scale: in.Body.Scale, Metadata: readMetadata(in.Body.Metadata),
	})
	if err != nil {
		return nil, httpkit.MarkReplayedError(err, replayed)
	}
	return &assetOutput{IdempotentReplayed: httpkit.MarkReplayed(replayed), Body: contract.ToAsset(asset)}, nil
}
