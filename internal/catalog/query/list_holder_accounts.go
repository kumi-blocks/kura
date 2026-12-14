package query

import (
	"context"

	"github.com/kumi-labs/kumi-core/go/ids"
	"github.com/kumi-labs/kumi-core/go/page"

	"github.com/kumi-labs/core-kura/internal/catalog/domain"
)

type ListHolderAccountsInput struct {
	HolderID ids.UUID
	Request  page.Request
}

type ListHolderAccounts struct {
	holders  domain.HolderRegistry
	accounts domain.AccountRepository
}

func NewListHolderAccounts(holders domain.HolderRegistry, accounts domain.AccountRepository) *ListHolderAccounts {
	return &ListHolderAccounts{holders: holders, accounts: accounts}
}

func (uc *ListHolderAccounts) Execute(ctx context.Context, in ListHolderAccountsInput) (result page.Page[domain.Account], err error) {
	ctx, span := startCatalogSpan(ctx, "list_holder_accounts")
	defer func() { endCatalogSpan(span, err) }()

	if err = uc.holders.CheckHolderExists(ctx, in.HolderID); err != nil {
		return page.Page[domain.Account]{}, err
	}
	holderID := in.HolderID
	items, err := uc.accounts.ListAccounts(ctx, domain.AccountFilter{HolderID: &holderID}, in.Request)
	if err != nil {
		return page.Page[domain.Account]{}, err
	}
	return page.Build(items, in.Request, cursorOfAccount), nil
}
