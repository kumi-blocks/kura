package domain

import (
	"context"
	"time"

	"github.com/kumi-labs/kumi-core/go/ids"
	"github.com/kumi-labs/kumi-core/go/page"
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
	GetAsset(ctx context.Context, code string) (Asset, error)
	ListAssets(ctx context.Context, req page.Request) ([]Asset, error)
}
