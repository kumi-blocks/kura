package command

import (
	"context"
	"testing"

	"github.com/kumi-labs/kumi-core/go/clock"
	"github.com/kumi-labs/kumi-core/go/errs"
	"github.com/kumi-labs/kumi-core/go/ids"
	"github.com/kumi-labs/kumi-core/go/page"

	"github.com/kumi-labs/core-kura/internal/catalog/domain"
)

type fakeCatalog struct {
	account  domain.Account
	holdings domain.AccountHoldings
	events   []domain.CatalogEvent
	updates  int
}

func (f *fakeCatalog) RunInTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}

func (f *fakeCatalog) RecordEvent(_ context.Context, event domain.CatalogEvent) error {
	f.events = append(f.events, event)
	return nil
}

func (f *fakeCatalog) CreateAccount(_ context.Context, account domain.Account) (domain.Account, error) {
	account.Version = 1
	f.account = account
	return account, nil
}

func (f *fakeCatalog) GetAccount(context.Context, ids.UUID) (domain.Account, error) {
	return f.account, nil
}

func (f *fakeCatalog) LockAccount(context.Context, ids.UUID) (domain.Account, error) {
	return f.account, nil
}

func (f *fakeCatalog) ListAccounts(context.Context, domain.AccountFilter, page.Request) ([]domain.Account, error) {
	return []domain.Account{f.account}, nil
}

func (f *fakeCatalog) UpdateAccount(_ context.Context, account domain.Account) (domain.Account, error) {
	f.updates++
	account.Version++
	f.account = account
	return account, nil
}

func (f *fakeCatalog) LockAccountHoldings(context.Context, ids.UUID) (domain.AccountHoldings, error) {
	return f.holdings, nil
}

func newUpdateAccount(f *fakeCatalog) *UpdateAccount {
	return NewUpdateAccount(f, f, f, f)
}

func closeChanges() domain.AccountChanges {
	closed := domain.AccountStatusClosed
	return domain.AccountChanges{Status: &closed}
}

func TestCloseIsRefusedWhileTheAccountHoldsValue(t *testing.T) {
	for label, holdings := range map[string]domain.AccountHoldings{
		"balance": {NonZeroBalances: 1},
		"hold":    {PendingHolds: 2},
	} {
		f := &fakeCatalog{account: domain.Account{ID: ids.NewV7(), Status: domain.AccountStatusActive, Version: 1}, holdings: holdings}
		_, err := newUpdateAccount(f).Execute(context.Background(), UpdateAccountInput{AccountID: f.account.ID, Changes: closeChanges()})
		if !errs.HasCode(err, domain.ErrAccountHasPendingBalanceOrHolds) {
			t.Errorf("%s: err = %v", label, err)
		}
		if f.updates != 0 || len(f.events) != 0 {
			t.Errorf("%s: updates = %d, events = %d", label, f.updates, len(f.events))
		}
	}
}

func TestCloseRecordsStatusChangedEvent(t *testing.T) {
	f := &fakeCatalog{account: domain.Account{ID: ids.NewV7(), Status: domain.AccountStatusBlocked, Version: 3}}
	account, err := newUpdateAccount(f).Execute(context.Background(), UpdateAccountInput{AccountID: f.account.ID, Changes: closeChanges()})
	if err != nil {
		t.Fatal(err)
	}
	if account.Status != domain.AccountStatusClosed || account.Version != 4 {
		t.Fatalf("account = %+v", account)
	}
	if len(f.events) != 1 || f.events[0].Verb != "status_changed" || f.events[0].Version != 4 {
		t.Fatalf("events = %+v", f.events)
	}
}

func TestUnchangedAccountIsNotWritten(t *testing.T) {
	name := "same"
	f := &fakeCatalog{account: domain.Account{ID: ids.NewV7(), Name: name, Status: domain.AccountStatusActive, Version: 2}}
	account, err := newUpdateAccount(f).Execute(context.Background(), UpdateAccountInput{AccountID: f.account.ID, Changes: domain.AccountChanges{Name: &name}})
	if err != nil || account.Version != 2 || f.updates != 0 || len(f.events) != 0 {
		t.Fatalf("account = %+v, err = %v, updates = %d, events = %d", account, err, f.updates, len(f.events))
	}
}

func TestCreateAccountDefaultsToCreditAndActive(t *testing.T) {
	f := &fakeCatalog{}
	account, err := NewCreateAccount(f, f, f, ids.NewGenerator(clock.System())).Execute(context.Background(), CreateAccountInput{LedgerID: ids.NewV7(), Alias: "@a", Name: "A"})
	if err != nil {
		t.Fatal(err)
	}
	if account.NormalSide != domain.NormalSideCredit || account.Status != domain.AccountStatusActive || account.ID.IsNil() {
		t.Fatalf("account = %+v", account)
	}
	if len(f.events) != 1 || f.events[0].Verb != "created" || f.events[0].AggregateType != domain.AggregateAccount {
		t.Fatalf("events = %+v", f.events)
	}
}
