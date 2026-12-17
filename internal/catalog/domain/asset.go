package domain

import (
	"context"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

const AggregateAsset = "asset"

type Asset struct {
	ID        ids.UUID
	Code      string
	Name      string
	Scale     int32
	Metadata  map[string]string
	Version   int64
	CreatedAt time.Time
}

type AssetRepository interface {
	CreateAsset(ctx context.Context, asset Asset) (Asset, error)
}
