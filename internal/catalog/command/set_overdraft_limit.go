package command

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/catalog/domain"
)

type SetOverdraftLimitInput struct {
	AccountID      ids.UUID
	Asset          string
	BalanceKey     string
	OverdraftLimit *int64
}

type SetOverdraftLimit struct {
	uow         domain.CatalogUnitOfWork
	accounts    domain.AccountRepository
	balanceKeys domain.BalanceKeyRepository
	events      domain.CatalogEventRecorder
	ids         *ids.Generator
}

func NewSetOverdraftLimit(uow domain.CatalogUnitOfWork, accounts domain.AccountRepository, balanceKeys domain.BalanceKeyRepository, events domain.CatalogEventRecorder, generator *ids.Generator) *SetOverdraftLimit {
	return &SetOverdraftLimit{uow: uow, accounts: accounts, balanceKeys: balanceKeys, events: events, ids: generator}
}

func (uc *SetOverdraftLimit) Execute(ctx context.Context, in SetOverdraftLimitInput) (balance domain.BalanceSnapshot, err error) {
	ctx, span := startCatalogSpan(ctx, "set_overdraft_limit")
	defer func() { endCatalogSpan(span, err) }()

	id, err := uc.ids.NewV7()
	if err != nil {
		return domain.BalanceSnapshot{}, err
	}
	key := in.BalanceKey
	if key == "" {
		key = domain.DefaultBalanceKey
	}
	err = uc.uow.RunInTx(ctx, func(ctx context.Context) error {
		account, lockErr := uc.accounts.LockAccount(ctx, in.AccountID)
		if lockErr != nil {
			return lockErr
		}
		if allowErr := checkOverdraftAllowed(account, in.OverdraftLimit); allowErr != nil {
			return allowErr
		}
		saved, inserted, saveErr := uc.balanceKeys.SaveBalanceKey(ctx, domain.BalanceKey{
			ID: id, AccountID: account.ID, Asset: in.Asset, Key: key, OverdraftLimit: in.OverdraftLimit,
		})
		if saveErr != nil {
			return saveErr
		}
		snapshot, readErr := uc.balanceKeys.ReadBalanceSnapshot(ctx, saved)
		if readErr != nil {
			return readErr
		}
		balance = snapshot
		verb := "updated"
		if inserted {
			verb = "created"
		}
		return uc.events.RecordEvent(ctx, domain.CatalogEvent{
			AggregateType: domain.AggregateBalanceKey, AggregateID: saved.ID.String(), Version: saved.Version,
			Verb: verb, Subject: balance,
		})
	})
	return balance, err
}

func checkOverdraftAllowed(account domain.Account, limit *int64) error {
	if account.Status == domain.AccountStatusClosed {
		return errs.Newf(domain.ErrAccountClosed, "account %s is closed", account.ID)
	}
	if limit != nil && !account.AllowOverdraft {
		return errs.New(errs.ValidationFailed, "overdraft_limit only applies to accounts with allow_overdraft").
			WithFields(errs.FieldError{Field: "overdraft_limit", Code: errs.InvalidField.Code, Message: "account does not allow overdraft"})
	}
	return nil
}
