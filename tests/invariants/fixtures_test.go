//go:build integration

package invariants

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/kura/internal/ledger/command"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/money"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

type account struct {
	ID             ids.UUID
	NormalSide     domain.Direction
	AllowOverdraft bool
	OverdraftLimit *int64
}

type book struct {
	tenant   tenancy.Tenant
	ledgerID ids.UUID
	funding  account
	accounts []account
}

func (b book) context() context.Context {
	return tenancy.WithTenant(context.Background(), b.tenant)
}

func newUseCase(txOptions ...postgres.TxOption) *command.CreateTransaction {
	return command.NewCreateTransaction(bootstrap.NewPostingStore(appDB, txOptions...), clock.System())
}

func createBook(t *testing.T, tenant tenancy.Tenant, accounts []account, assets ...money.Asset) book {
	t.Helper()
	b := book{tenant: tenant, ledgerID: ids.NewV7(), funding: account{ID: ids.NewV7(), NormalSide: domain.DirectionCredit, AllowOverdraft: true}}
	for _, a := range accounts {
		if a.ID.IsNil() {
			a.ID = ids.NewV7()
		}
		if a.NormalSide == "" {
			a.NormalSide = domain.DirectionCredit
		}
		b.accounts = append(b.accounts, a)
	}
	err := appDB.InTx(b.context(), func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO ledgers (id, tenant_id, name) VALUES ($1, $2, $3)`, b.ledgerID, tenant.ID, "book-"+b.ledgerID.String()); err != nil {
			return err
		}
		for _, asset := range assets {
			if _, err := tx.Exec(ctx, `INSERT INTO assets (id, tenant_id, code, name, scale) VALUES ($1, $2, $3, $3, 2)
ON CONFLICT (tenant_id, code) DO NOTHING`, ids.NewV7(), tenant.ID, string(asset)); err != nil {
				return err
			}
		}
		for _, a := range append([]account{b.funding}, b.accounts...) {
			if err := insertAccount(ctx, tx, tenant, b.ledgerID, a, assets); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("create book: %v", err)
	}
	return b
}

func insertAccount(ctx context.Context, tx pgx.Tx, tenant tenancy.Tenant, ledgerID ids.UUID, a account, assets []money.Asset) error {
	if _, err := tx.Exec(ctx, `INSERT INTO accounts (id, tenant_id, ledger_id, alias, normal_side, allow_overdraft)
VALUES ($1, $2, $3, $4, $5, $6)`, a.ID, tenant.ID, ledgerID, "@"+a.ID.String(), string(a.NormalSide), a.AllowOverdraft); err != nil {
		return err
	}
	if a.OverdraftLimit == nil {
		return nil
	}
	for _, asset := range assets {
		if _, err := tx.Exec(ctx, `INSERT INTO balance_keys (id, tenant_id, account_id, asset_code, key, overdraft_limit)
VALUES ($1, $2, $3, $4, 'default', $5)`, ids.NewV7(), tenant.ID, a.ID, string(asset), *a.OverdraftLimit); err != nil {
			return err
		}
	}
	return nil
}

func buildTransfer(b book, from, to account, amount int64) domain.Posting {
	return domain.Posting{
		LedgerID: b.ledgerID,
		Legs: []domain.Leg{
			{AccountID: from.ID, Direction: directionToDecrease(from), Amount: amount, Asset: "BRL", BalanceKey: domain.DefaultBalanceKey},
			{AccountID: to.ID, Direction: to.NormalSide, Amount: amount, Asset: "BRL", BalanceKey: domain.DefaultBalanceKey},
		},
	}
}

func directionToDecrease(a account) domain.Direction {
	if a.NormalSide == domain.DirectionCredit {
		return domain.DirectionDebit
	}
	return domain.DirectionCredit
}

func fund(t *testing.T, uc *command.CreateTransaction, b book, to account, amount int64) {
	t.Helper()
	posting := domain.Posting{LedgerID: b.ledgerID, Legs: []domain.Leg{
		{AccountID: b.funding.ID, Direction: domain.DirectionDebit, Amount: amount, Asset: "BRL", BalanceKey: domain.DefaultBalanceKey},
		{AccountID: to.ID, Direction: to.NormalSide, Amount: amount, Asset: "BRL", BalanceKey: domain.DefaultBalanceKey},
	}}
	if _, err := uc.Execute(b.context(), command.CreateTransactionInput{IdempotencyKey: ids.NewV7().String(), Posting: posting}); err != nil {
		t.Fatalf("fund %s: %v", to.ID, err)
	}
}
