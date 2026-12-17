package command

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/holders/domain"
)

type CreateHolderInput struct {
	Document domain.Document
	Type     domain.HolderType
	Name     string
	Metadata map[string]string
}

type CreateHolder struct {
	uow     domain.HolderUnitOfWork
	holders domain.HolderRepository
	events  domain.HolderEventRecorder
	ids     *ids.Generator
}

func NewCreateHolder(uow domain.HolderUnitOfWork, holders domain.HolderRepository, events domain.HolderEventRecorder, generator *ids.Generator) *CreateHolder {
	return &CreateHolder{uow: uow, holders: holders, events: events, ids: generator}
}

func (uc *CreateHolder) Execute(ctx context.Context, in CreateHolderInput) (holder domain.Holder, err error) {
	ctx, span := startHolderSpan(ctx, "create_holder")
	defer func() { endHolderSpan(span, err) }()

	id, err := uc.ids.NewV7()
	if err != nil {
		return domain.Holder{}, err
	}
	err = uc.uow.RunInTx(ctx, func(ctx context.Context) error {
		created, createErr := uc.holders.CreateHolder(ctx, domain.Holder{
			ID: id, Document: in.Document, Type: in.Type, Name: in.Name,
			Status: domain.HolderStatusActive, Metadata: in.Metadata,
		})
		if createErr != nil {
			return createErr
		}
		holder = created
		return uc.events.RecordEvent(ctx, domain.HolderEvent{
			AggregateID: holder.ID.String(), Version: holder.Version, Verb: "created", Holder: holder,
		})
	})
	return holder, err
}
