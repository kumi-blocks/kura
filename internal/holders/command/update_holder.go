package command

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/holders/domain"
)

type UpdateHolderInput struct {
	HolderID ids.UUID
	Changes  domain.HolderChanges
}

type UpdateHolder struct {
	uow     domain.HolderUnitOfWork
	holders domain.HolderRepository
	events  domain.HolderEventRecorder
}

func NewUpdateHolder(uow domain.HolderUnitOfWork, holders domain.HolderRepository, events domain.HolderEventRecorder) *UpdateHolder {
	return &UpdateHolder{uow: uow, holders: holders, events: events}
}

func (uc *UpdateHolder) Execute(ctx context.Context, in UpdateHolderInput) (holder domain.Holder, err error) {
	ctx, span := startHolderSpan(ctx, "update_holder")
	defer func() { endHolderSpan(span, err) }()

	err = uc.uow.RunInTx(ctx, func(ctx context.Context) error {
		current, lockErr := uc.holders.LockHolder(ctx, in.HolderID)
		if lockErr != nil {
			return lockErr
		}
		changed, modified := current.ApplyChanges(in.Changes)
		if !modified {
			holder = current
			return nil
		}
		updated, updateErr := uc.holders.UpdateHolder(ctx, changed)
		if updateErr != nil {
			return updateErr
		}
		holder = updated
		return uc.events.RecordEvent(ctx, domain.HolderEvent{
			AggregateID: holder.ID.String(), Version: holder.Version, Verb: "updated", Holder: holder,
		})
	})
	return holder, err
}
