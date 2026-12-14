package query

import (
	"context"

	"github.com/kumi-labs/kumi-core/go/page"

	"github.com/kumi-labs/core-kura/internal/catalog/domain"
)

type ListAccountsInput struct {
	Filter  domain.AccountFilter
	Request page.Request
}

type ListAccounts struct {
	accounts domain.AccountRepository
}

func NewListAccounts(accounts domain.AccountRepository) *ListAccounts {
	return &ListAccounts{accounts: accounts}
}

func (uc *ListAccounts) Execute(ctx context.Context, in ListAccountsInput) (result page.Page[domain.Account], err error) {
	ctx, span := startCatalogSpan(ctx, "list_accounts")
	defer func() { endCatalogSpan(span, err) }()

	items, err := uc.accounts.ListAccounts(ctx, in.Filter, in.Request)
	if err != nil {
		return page.Page[domain.Account]{}, err
	}
	return page.Build(items, in.Request, cursorOfAccount), nil
}

func cursorOfAccount(item domain.Account) page.Cursor {
	return page.Cursor{ID: item.ID}
}
