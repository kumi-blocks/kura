package command

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/catalog/domain"
)

type UpdateAccountInput struct {
	AccountID ids.UUID
	Changes   domain.AccountChanges
}

type UpdateAccount struct {
	uow      domain.CatalogUnitOfWork
	accounts domain.AccountRepository
	holdings domain.AccountHoldingsReader
	events   domain.CatalogEventRecorder
}

func NewUpdateAccount(uow domain.CatalogUnitOfWork, accounts domain.AccountRepository, holdings domain.AccountHoldingsReader, events domain.CatalogEventRecorder) *UpdateAccount {
	return &UpdateAccount{uow: uow, accounts: accounts, holdings: holdings, events: events}
}

func (uc *UpdateAccount) Execute(ctx context.Context, in UpdateAccountInput) (account domain.Account, err error) {
	ctx, span := startCatalogSpan(ctx, "update_account")
	defer func() { endCatalogSpan(span, err) }()

	err = uc.uow.RunInTx(ctx, func(ctx context.Context) error {
		current, lockErr := uc.accounts.LockAccount(ctx, in.AccountID)
		if lockErr != nil {
			return lockErr
		}
		changed, modified, changeErr := current.ApplyChanges(in.Changes)
		if changeErr != nil {
			return changeErr
		}
		if !modified {
			account = current
			return nil
		}
		if changed.Status == domain.AccountStatusClosed && current.Status != domain.AccountStatusClosed {
			if closeErr := uc.checkClosable(ctx, current.ID); closeErr != nil {
				return closeErr
			}
		}
		updated, updateErr := uc.accounts.UpdateAccount(ctx, changed)
		if updateErr != nil {
			return updateErr
		}
		account = updated
		verb := "updated"
		if account.Status != current.Status {
			verb = "status_changed"
		}
		return uc.events.RecordEvent(ctx, domain.CatalogEvent{
			AggregateType: domain.AggregateAccount, AggregateID: account.ID.String(), Version: account.Version,
			Verb: verb, Subject: account,
		})
	})
	return account, err
}

func (uc *UpdateAccount) checkClosable(ctx context.Context, accountID ids.UUID) error {
	holdings, err := uc.holdings.LockAccountHoldings(ctx, accountID)
	if err != nil {
		return err
	}
	if !holdings.IsEmpty() {
		return errs.Newf(domain.ErrAccountHasPendingBalanceOrHolds,
			"account %s has %d balances other than zero and %d pending holds",
			accountID, holdings.NonZeroBalances, holdings.PendingHolds)
	}
	return nil
}
