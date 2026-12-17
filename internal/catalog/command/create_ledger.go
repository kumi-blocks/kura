package command

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/catalog/domain"
)

type CreateLedgerInput struct {
	Name     string
	Timezone string
	Metadata map[string]string
}

type CreateLedger struct {
	uow     domain.CatalogUnitOfWork
	ledgers domain.LedgerRepository
	events  domain.CatalogEventRecorder
	ids     *ids.Generator
}

func NewCreateLedger(uow domain.CatalogUnitOfWork, ledgers domain.LedgerRepository, events domain.CatalogEventRecorder, generator *ids.Generator) *CreateLedger {
	return &CreateLedger{uow: uow, ledgers: ledgers, events: events, ids: generator}
}

func (uc *CreateLedger) Execute(ctx context.Context, in CreateLedgerInput) (ledger domain.Ledger, err error) {
	ctx, span := startCatalogSpan(ctx, "create_ledger")
	defer func() { endCatalogSpan(span, err) }()

	id, err := uc.ids.NewV7()
	if err != nil {
		return domain.Ledger{}, err
	}
	timezone := in.Timezone
	if timezone == "" {
		timezone = domain.DefaultTimezone
	}
	err = uc.uow.RunInTx(ctx, func(ctx context.Context) error {
		created, createErr := uc.ledgers.CreateLedger(ctx, domain.Ledger{ID: id, Name: in.Name, Timezone: timezone, Metadata: in.Metadata})
		if createErr != nil {
			return createErr
		}
		ledger = created
		return uc.events.RecordEvent(ctx, domain.CatalogEvent{
			AggregateType: domain.AggregateLedger, AggregateID: ledger.ID.String(), Version: ledger.Version,
			Verb: "created", Subject: ledger,
		})
	})
	return ledger, err
}
