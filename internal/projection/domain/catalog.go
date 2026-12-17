package domain

import (
	"context"
	"encoding/json"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/page"
)

// Snapshot is the projected body of a resource at one version. Key is the code that orders resources
// listed by code (routes); it is empty for the ones listed by id.
type Snapshot struct {
	ID      ids.UUID
	Key     string
	Version int64
	Body    json.RawMessage
}

type Ledger struct {
	Snapshot
}

type Asset struct {
	Snapshot
	Code string
}

type Account struct {
	Snapshot
	LedgerID   ids.UUID
	HolderID   *ids.UUID
	ExternalID *string
	Alias      string
}

type Route struct {
	Snapshot
	LedgerID ids.UUID
	Code     string
}

type FeePackage struct {
	Snapshot
	LedgerID  ids.UUID
	RouteCode string
}

type Holder struct {
	Snapshot
	Type   string
	Status string
}

type AccountFilter struct {
	LedgerID   *ids.UUID
	ExternalID *string
	Alias      *string
	HolderID   *ids.UUID
}

type HolderFilter struct {
	Type   *string
	Status *string
}

// RouteRef names a route of a ledger, or its fee package. Version 0 is the latest version.
type RouteRef struct {
	LedgerID ids.UUID
	Code     string
	Version  int64
}

type CatalogProjector interface {
	SaveLedger(ctx context.Context, ledger Ledger) error
	SaveAsset(ctx context.Context, asset Asset) error
	SaveAccount(ctx context.Context, account Account) error
	SaveRoute(ctx context.Context, route Route) error
	SaveFeePackage(ctx context.Context, pkg FeePackage) error
	SaveHolder(ctx context.Context, holder Holder) error
}

type CatalogReadModel interface {
	GetLedger(ctx context.Context, id ids.UUID) (Snapshot, error)
	ListLedgers(ctx context.Context, req page.Request) ([]Snapshot, error)
	GetAsset(ctx context.Context, code string) (Snapshot, error)
	ListAssets(ctx context.Context, req page.Request) ([]Snapshot, error)
	GetAccount(ctx context.Context, id ids.UUID) (Snapshot, error)
	ListAccounts(ctx context.Context, filter AccountFilter, req page.Request) ([]Snapshot, error)
	GetRoute(ctx context.Context, ref RouteRef) (Snapshot, error)
	ListRoutes(ctx context.Context, ledgerID ids.UUID, req page.Request) ([]Snapshot, error)
	GetFeePackage(ctx context.Context, ref RouteRef) (Snapshot, error)
	GetHolder(ctx context.Context, id ids.UUID) (Snapshot, error)
	ListHolders(ctx context.Context, filter HolderFilter, req page.Request) ([]Snapshot, error)
}
