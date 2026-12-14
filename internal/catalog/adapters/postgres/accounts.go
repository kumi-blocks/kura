package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-labs/kumi-core/go/errs"
	"github.com/kumi-labs/kumi-core/go/ids"
	"github.com/kumi-labs/kumi-core/go/page"

	"github.com/kumi-labs/core-kura/internal/catalog/domain"
	"github.com/kumi-labs/core-kura/internal/holders/holdersapi"
)

const accountHolderConstraint = "accounts_holder_fk"

const accountColumns = "id, ledger_id, holder_id, external_id, alias, name, normal_side, status, allow_overdraft, metadata, version, created_at"

func (s *Store) CreateAccount(ctx context.Context, account domain.Account) (domain.Account, error) {
	var created domain.Account
	err := s.runOperation(ctx, "create_account", func(ctx context.Context, tx pgx.Tx) error {
		row := tx.QueryRow(ctx,
			`INSERT INTO accounts (id, tenant_id, ledger_id, holder_id, external_id, alias, name, normal_side, status, allow_overdraft, metadata)
			 VALUES ($1, current_setting('kumi.tenant_id')::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10)
			 RETURNING `+accountColumns,
			account.ID, account.LedgerID, account.HolderID, account.ExternalID, account.Alias, account.Name,
			account.NormalSide, account.Status, account.AllowOverdraft, nonNilMetadata(account.Metadata))
		var err error
		created, err = scanAccount(row)
		switch {
		case isPgError(err, codeUniqueViolation):
			return errs.New(errs.Conflict, "an account with this alias or external_id already exists")
		case isConstraintError(err, codeForeignKeyViolation, accountHolderConstraint):
			return errs.Newf(holdersapi.ErrUnknownHolder, "holder %s does not exist", *account.HolderID)
		case isPgError(err, codeForeignKeyViolation):
			return errs.Newf(domain.ErrUnknownLedger, "ledger %s does not exist", account.LedgerID)
		}
		return err
	})
	return created, err
}

func (s *Store) GetAccount(ctx context.Context, id ids.UUID) (domain.Account, error) {
	return s.selectAccount(ctx, "get_account", "SELECT "+accountColumns+" FROM accounts WHERE id = $1", id)
}

func (s *Store) LockAccount(ctx context.Context, id ids.UUID) (domain.Account, error) {
	return s.selectAccount(ctx, "lock_account", "SELECT "+accountColumns+" FROM accounts WHERE id = $1 FOR UPDATE", id)
}

func (s *Store) selectAccount(ctx context.Context, operation, query string, id ids.UUID) (domain.Account, error) {
	var account domain.Account
	err := s.runOperation(ctx, operation, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		account, err = scanAccount(tx.QueryRow(ctx, query, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return errs.Newf(errs.NotFound, "account %s not found", id)
		}
		return err
	})
	return account, err
}

func (s *Store) ListAccounts(ctx context.Context, filter domain.AccountFilter, req page.Request) ([]domain.Account, error) {
	var result []domain.Account
	err := s.runOperation(ctx, "list_accounts", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT `+accountColumns+` FROM accounts
			 WHERE ($1::uuid IS NULL OR id < $1)
			   AND ($2::uuid IS NULL OR ledger_id = $2)
			   AND ($3::text IS NULL OR external_id = $3)
			   AND ($4::text IS NULL OR alias = $4)
			   AND ($5::uuid IS NULL OR holder_id = $5)
			 ORDER BY id DESC LIMIT $6`,
			readAfterID(req), filter.LedgerID, filter.ExternalID, filter.Alias, filter.HolderID, req.FetchLimit())
		if err != nil {
			return err
		}
		result, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Account, error) { return scanAccount(row) })
		return err
	})
	return result, err
}

func (s *Store) UpdateAccount(ctx context.Context, account domain.Account) (domain.Account, error) {
	var updated domain.Account
	err := s.runOperation(ctx, "update_account", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		updated, err = scanAccount(tx.QueryRow(ctx,
			`UPDATE accounts
			 SET name = $3, status = $4, metadata = $5, holder_id = $6, version = version + 1, updated_at = now()
			 WHERE id = $1 AND version = $2
			 RETURNING `+accountColumns,
			account.ID, account.Version, account.Name, account.Status, nonNilMetadata(account.Metadata), account.HolderID))
		if isConstraintError(err, codeForeignKeyViolation, accountHolderConstraint) {
			return errs.Newf(holdersapi.ErrUnknownHolder, "holder %s does not exist", *account.HolderID)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return errs.Newf(errs.Conflict, "account %s changed concurrently", account.ID)
		}
		return err
	})
	return updated, err
}

func scanAccount(row pgx.Row) (domain.Account, error) {
	var a domain.Account
	err := row.Scan(&a.ID, &a.LedgerID, &a.HolderID, &a.ExternalID, &a.Alias, &a.Name, &a.NormalSide, &a.Status,
		&a.AllowOverdraft, &a.Metadata, &a.Version, &a.CreatedAt)
	return a, err
}
