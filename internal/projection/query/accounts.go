package query

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/page"

	"github.com/kumi-blocks/kura/internal/projection/domain"
)

type GetAccountInput struct {
	ID         ids.UUID
	MinVersion *int64
}

type GetAccount struct {
	readModel domain.CatalogReadModel
}

func NewGetAccount(readModel domain.CatalogReadModel) *GetAccount {
	return &GetAccount{readModel: readModel}
}

func (uc *GetAccount) Execute(ctx context.Context, in GetAccountInput) (domain.Snapshot, error) {
	return readSnapshot(ctx, "get_account", in.MinVersion, func(ctx context.Context) (domain.Snapshot, error) {
		return uc.readModel.GetAccount(ctx, in.ID)
	})
}

type ListAccountsInput struct {
	Filter  domain.AccountFilter
	Request page.Request
}

type ListAccounts struct {
	readModel domain.CatalogReadModel
}

func NewListAccounts(readModel domain.CatalogReadModel) *ListAccounts {
	return &ListAccounts{readModel: readModel}
}

func (uc *ListAccounts) Execute(ctx context.Context, in ListAccountsInput) (page.Page[domain.Snapshot], error) {
	return listSnapshots(ctx, "list_accounts", in.Request, cursorOfID, func(ctx context.Context) ([]domain.Snapshot, error) {
		return uc.readModel.ListAccounts(ctx, in.Filter, in.Request)
	})
}

type ListHolderAccountsInput struct {
	HolderID ids.UUID
	Request  page.Request
}

// ListHolderAccounts lists the accounts of a holder, and answers not found for a holder the read model does not have.
type ListHolderAccounts struct {
	readModel domain.CatalogReadModel
}

func NewListHolderAccounts(readModel domain.CatalogReadModel) *ListHolderAccounts {
	return &ListHolderAccounts{readModel: readModel}
}

func (uc *ListHolderAccounts) Execute(ctx context.Context, in ListHolderAccountsInput) (page.Page[domain.Snapshot], error) {
	return listSnapshots(ctx, "list_holder_accounts", in.Request, cursorOfID, func(ctx context.Context) ([]domain.Snapshot, error) {
		if _, err := uc.readModel.GetHolder(ctx, in.HolderID); err != nil {
			return nil, err
		}
		holderID := in.HolderID
		return uc.readModel.ListAccounts(ctx, domain.AccountFilter{HolderID: &holderID}, in.Request)
	})
}
