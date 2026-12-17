package httpapi

import (
	"context"

	"github.com/kumi-blocks/kura/internal/catalog/command"
	"github.com/kumi-blocks/kura/internal/catalog/contract"
)

func (c *CatalogRoutes) createAsset(ctx context.Context, in *createAssetInput) (*assetOutput, error) {
	asset, err := c.useCases.CreateAsset.Execute(ctx, command.CreateAssetInput{
		Code: in.Body.Code, Name: in.Body.Name, Scale: in.Body.Scale, Metadata: readMetadata(in.Body.Metadata),
	})
	if err != nil {
		return nil, err
	}
	return &assetOutput{Body: contract.ToAsset(asset)}, nil
}
