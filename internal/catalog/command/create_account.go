package command

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/catalog/domain"
)

type CreateAccountInput struct {
	LedgerID       ids.UUID
	HolderID       *ids.UUID
	ExternalID     *string
	Alias          string
	Name           string
	NormalSide     domain.NormalSide
	AllowOverdraft bool
	Metadata       map[string]string
}

type CreateAccount struct {
	uow      domain.CatalogUnitOfWork
	accounts domain.AccountRepository
	events   domain.CatalogEventRecorder
	ids      *ids.Generator
}

func NewCreateAccount(uow domain.CatalogUnitOfWork, accounts domain.AccountRepository, events domain.CatalogEventRecorder, generator *ids.Generator) *CreateAccount {
	return &CreateAccount{uow: uow, accounts: accounts, events: events, ids: generator}
}

func (uc *CreateAccount) Execute(ctx context.Context, in CreateAccountInput) (account domain.Account, err error) {
	ctx, span := startCatalogSpan(ctx, "create_account")
	defer func() { endCatalogSpan(span, err) }()

	id, err := uc.ids.NewV7()
	if err != nil {
		return domain.Account{}, err
	}
	normalSide := in.NormalSide
	if normalSide == "" {
		normalSide = domain.NormalSideCredit
	}
	err = uc.uow.RunInTx(ctx, func(ctx context.Context) error {
		created, createErr := uc.accounts.CreateAccount(ctx, domain.Account{
			ID: id, LedgerID: in.LedgerID, HolderID: in.HolderID, ExternalID: in.ExternalID, Alias: in.Alias, Name: in.Name,
			NormalSide: normalSide, Status: domain.AccountStatusActive, AllowOverdraft: in.AllowOverdraft, Metadata: in.Metadata,
		})
		if createErr != nil {
			return createErr
		}
		account = created
		return uc.events.RecordEvent(ctx, domain.CatalogEvent{
			AggregateType: domain.AggregateAccount, AggregateID: account.ID.String(), Version: account.Version,
			Verb: "created", Subject: account,
		})
	})
	return account, err
}
