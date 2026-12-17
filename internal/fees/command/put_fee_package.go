package command

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/fees/domain"
)

type PutFeePackageInput struct {
	LedgerID  ids.UUID
	RouteCode string
	Draft     domain.FeePackageDraft
}

type PutFeePackageOutput struct {
	Package domain.FeePackage
	Created bool
}

type PutFeePackage struct {
	uow      domain.FeeUnitOfWork
	packages domain.FeePackageRepository
	events   domain.FeeEventRecorder
	ids      *ids.Generator
}

func NewPutFeePackage(uow domain.FeeUnitOfWork, packages domain.FeePackageRepository, events domain.FeeEventRecorder, generator *ids.Generator) *PutFeePackage {
	return &PutFeePackage{uow: uow, packages: packages, events: events, ids: generator}
}

func (uc *PutFeePackage) Execute(ctx context.Context, in PutFeePackageInput) (out PutFeePackageOutput, err error) {
	ctx, span := startFeeSpan(ctx, "put_fee_package")
	defer func() { endFeeSpan(span, err) }()

	id, err := uc.ids.NewV7()
	if err != nil {
		return PutFeePackageOutput{}, err
	}
	next := domain.NewFeePackage(id, in.LedgerID, in.RouteCode, in.Draft)
	if validateErr := next.Validate(); validateErr != nil {
		return PutFeePackageOutput{}, validateErr
	}
	err = uc.uow.RunInTx(ctx, func(ctx context.Context) error {
		if checkErr := uc.packages.CheckFeeReferences(ctx, in.LedgerID, next.ListFixedAccountIDs(), next.ListAssets()); checkErr != nil {
			return checkErr
		}
		route, routeErr := uc.packages.LoadLatestRoute(ctx, in.LedgerID, in.RouteCode)
		if routeErr != nil {
			return routeErr
		}
		if mismatchErr := next.CheckRoute(route); mismatchErr != nil {
			return mismatchErr
		}
		current, found, lockErr := uc.packages.LockLatestFeePackage(ctx, in.LedgerID, in.RouteCode)
		if lockErr != nil {
			return lockErr
		}
		verb := "created"
		if found {
			next, verb = current.PublishVersion(id, in.Draft), "updated"
		}
		saved, insertErr := uc.packages.InsertFeePackage(ctx, next)
		if insertErr != nil {
			return insertErr
		}
		out = PutFeePackageOutput{Package: saved, Created: !found}
		return recordFeeEvent(ctx, uc.events, saved, verb)
	})
	return out, err
}

func recordFeeEvent(ctx context.Context, events domain.FeeEventRecorder, pkg domain.FeePackage, verb string) error {
	return events.RecordEvent(ctx, domain.FeeEvent{AggregateID: pkg.BuildAggregateID(), Version: pkg.Version, Verb: verb, Package: pkg})
}
