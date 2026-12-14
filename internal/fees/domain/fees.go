package domain

import (
	"context"

	"github.com/kumi-labs/kumi-core/go/ids"

	"github.com/kumi-labs/core-kura/internal/catalog/catalogapi"
)

type FeeUnitOfWork interface {
	RunInTx(ctx context.Context, fn func(ctx context.Context) error) error
}

type FeePackageRepository interface {
	InsertFeePackage(ctx context.Context, pkg FeePackage) (FeePackage, error)
	LockLatestFeePackage(ctx context.Context, ledgerID ids.UUID, routeCode string) (FeePackage, bool, error)
	GetFeePackage(ctx context.Context, ledgerID ids.UUID, routeCode string) (FeePackage, error)
	GetFeePackageVersion(ctx context.Context, ledgerID ids.UUID, routeCode string, version int64) (FeePackage, error)
	LoadLatestRoute(ctx context.Context, ledgerID ids.UUID, routeCode string) (catalogapi.Route, error)
	CheckFeeReferences(ctx context.Context, ledgerID ids.UUID, accountIDs []ids.UUID, assets []string) error
}

type FeeEvent struct {
	AggregateID string
	Version     int64
	Verb        string
	Package     FeePackage
}

type FeeEventRecorder interface {
	RecordEvent(ctx context.Context, event FeeEvent) error
}
