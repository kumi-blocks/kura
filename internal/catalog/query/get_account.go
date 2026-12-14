package query

import (
	"context"

	"github.com/kumi-labs/kumi-core/go/ids"

	"github.com/kumi-labs/core-kura/internal/catalog/domain"
)

type GetAccountInput struct {
	ID         ids.UUID
	MinVersion *int64
}

type GetAccount struct {
	accounts domain.AccountRepository
}

func NewGetAccount(accounts domain.AccountRepository) *GetAccount {
	return &GetAccount{accounts: accounts}
}

func (uc *GetAccount) Execute(ctx context.Context, in GetAccountInput) (result domain.Account, err error) {
	ctx, span := startCatalogSpan(ctx, "get_account")
	defer func() { endCatalogSpan(span, err) }()

	if result, err = uc.accounts.GetAccount(ctx, in.ID); err != nil {
		return domain.Account{}, err
	}
	return result, checkMinVersion(result.Version, in.MinVersion)
}
