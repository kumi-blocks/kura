package command

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/fees/domain"
)

type DeactivateFeePackageInput struct {
	LedgerID  ids.UUID
	RouteCode string
}

type DeactivateFeePackage struct {
	uow      domain.FeeUnitOfWork
	packages domain.FeePackageRepository
	events   domain.FeeEventRecorder
	ids      *ids.Generator
}

func NewDeactivateFeePackage(uow domain.FeeUnitOfWork, packages domain.FeePackageRepository, events domain.FeeEventRecorder, generator *ids.Generator) *DeactivateFeePackage {
	return &DeactivateFeePackage{uow: uow, packages: packages, events: events, ids: generator}
}

func (uc *DeactivateFeePackage) Execute(ctx context.Context, in DeactivateFeePackageInput) (pkg domain.FeePackage, err error) {
	ctx, span := startFeeSpan(ctx, "deactivate_fee_package")
	defer func() { endFeeSpan(span, err) }()

	id, err := uc.ids.NewV7()
	if err != nil {
		return domain.FeePackage{}, err
	}
	err = uc.uow.RunInTx(ctx, func(ctx context.Context) error {
		current, found, lockErr := uc.packages.LockLatestFeePackage(ctx, in.LedgerID, in.RouteCode)
		if lockErr != nil {
			return lockErr
		}
		if !found {
			return errs.Newf(errs.NotFound, "route %s has no fee package", in.RouteCode)
		}
		next, changed := current.Deactivate(id)
		if !changed {
			pkg = current
			return nil
		}
		deactivated, insertErr := uc.packages.InsertFeePackage(ctx, next)
		if insertErr != nil {
			return insertErr
		}
		pkg = deactivated
		return recordFeeEvent(ctx, uc.events, pkg, "deactivated")
	})
	return pkg, err
}
