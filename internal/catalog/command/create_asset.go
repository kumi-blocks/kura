package command

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/catalog/domain"
)

type CreateAssetInput struct {
	Code     string
	Name     string
	Scale    int32
	Metadata map[string]string
}

type CreateAsset struct {
	uow    domain.CatalogUnitOfWork
	assets domain.AssetRepository
	events domain.CatalogEventRecorder
	ids    *ids.Generator
}

func NewCreateAsset(uow domain.CatalogUnitOfWork, assets domain.AssetRepository, events domain.CatalogEventRecorder, generator *ids.Generator) *CreateAsset {
	return &CreateAsset{uow: uow, assets: assets, events: events, ids: generator}
}

func (uc *CreateAsset) Execute(ctx context.Context, in CreateAssetInput) (asset domain.Asset, err error) {
	ctx, span := startCatalogSpan(ctx, "create_asset")
	defer func() { endCatalogSpan(span, err) }()

	id, err := uc.ids.NewV7()
	if err != nil {
		return domain.Asset{}, err
	}
	err = uc.uow.RunInTx(ctx, func(ctx context.Context) error {
		created, createErr := uc.assets.CreateAsset(ctx, domain.Asset{ID: id, Code: in.Code, Name: in.Name, Scale: in.Scale, Metadata: in.Metadata})
		if createErr != nil {
			return createErr
		}
		asset = created
		return uc.events.RecordEvent(ctx, domain.CatalogEvent{
			AggregateType: domain.AggregateAsset, AggregateID: asset.ID.String(), Version: asset.Version,
			Verb: "created", Subject: asset,
		})
	})
	return asset, err
}
