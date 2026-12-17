package httpapi

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/kura/internal/catalog/command"
	"github.com/kumi-blocks/kura/internal/catalog/contract"
	"github.com/kumi-blocks/kura/internal/catalog/domain"
	"github.com/kumi-blocks/kura/internal/platform/contractkit"
)

func (c *CatalogRoutes) createAccount(ctx context.Context, in *createAccountInput) (*accountOutput, error) {
	body := in.Body
	input := command.CreateAccountInput{
		LedgerID: contractkit.FromID(body.LedgerId), HolderID: readOptionalID(body.HolderId), ExternalID: body.ExternalId,
		Alias: body.Alias, Name: body.Name, Metadata: readMetadata(body.Metadata),
	}
	if body.NormalSide != nil {
		input.NormalSide = domain.NormalSide(*body.NormalSide)
	}
	if body.AllowOverdraft != nil {
		input.AllowOverdraft = *body.AllowOverdraft
	}
	account, err := c.useCases.CreateAccount.Execute(ctx, input)
	if err != nil {
		return nil, err
	}
	return &accountOutput{Body: contract.ToAccount(account)}, nil
}

func readOptionalID(id *apitypes.Id) *ids.UUID {
	if id == nil {
		return nil
	}
	converted := contractkit.FromID(*id)
	return &converted
}

func (c *CatalogRoutes) updateAccount(ctx context.Context, in *updateAccountInput) (*accountOutput, error) {
	body := in.Body
	changes := domain.AccountChanges{Name: body.Name, HolderID: readOptionalID(body.HolderId), Metadata: readMetadata(body.Metadata)}
	if body.Status != nil {
		status := domain.AccountStatus(*body.Status)
		changes.Status = &status
	}
	account, err := c.useCases.UpdateAccount.Execute(ctx, command.UpdateAccountInput{AccountID: in.AccountID, Changes: changes})
	if err != nil {
		return nil, err
	}
	return &accountOutput{Body: contract.ToAccount(account)}, nil
}
