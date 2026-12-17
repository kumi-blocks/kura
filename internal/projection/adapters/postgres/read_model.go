package postgres

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/page"

	"github.com/kumi-blocks/kura/internal/projection/domain"
)

// balanceSelect answers the current balance when $1 is null, and otherwise the balance as of $1, built from
// the recorded changes up to the projected version. Only the current overdraft limit is kept.
const balanceSelect = `
	SELECT b.account_id, b.asset_code, b.balance_key,
	       CASE WHEN $1::timestamptz IS NULL THEN b.posted ELSE coalesce(h.posted, 0) END,
	       CASE WHEN $1::timestamptz IS NULL THEN b.on_hold ELSE h.on_hold END,
	       b.overdraft_limit,
	       CASE WHEN $1::timestamptz IS NULL THEN b.version ELSE h.version END,
	       CASE WHEN $1::timestamptz IS NULL THEN b.updated_at ELSE h.changed_at END
	FROM balances b
	LEFT JOIN LATERAL (
	    SELECT max(c.version) AS version, coalesce(sum(c.on_hold_delta), 0) AS on_hold, max(c.changed_at) AS changed_at,
	           (SELECT p.posted_after FROM balance_changes p
	            WHERE p.account_id = b.account_id AND p.asset_code = b.asset_code AND p.balance_key = b.balance_key
	              AND p.posted_after IS NOT NULL AND p.version <= b.version AND p.changed_at <= $1
	            ORDER BY p.version DESC LIMIT 1) AS posted
	    FROM balance_changes c
	    WHERE $1::timestamptz IS NOT NULL
	      AND c.account_id = b.account_id AND c.asset_code = b.asset_code AND c.balance_key = b.balance_key
	      AND c.version <= b.version AND c.changed_at <= $1
	) h ON true
	WHERE ($1::timestamptz IS NULL OR h.version IS NOT NULL)`

const statementColumns = `e.account_id, e.asset_code, e.balance_key, e.version, e.entry_id, e.transaction_id, e.kind, e.direction,
	e.amount, e.balance_before, e.balance_after, e.description, e.created_at,
	(t.body->>'group_id')::uuid, (t.body->>'reversal_of')::uuid, (t.body->>'reversed_by')::uuid,
	(SELECT (x->>'reversed_amount')::bigint FROM jsonb_array_elements(t.body->'entries') x WHERE x->>'id' = e.entry_id::text)`

func (s *Store) GetTransaction(ctx context.Context, id ids.UUID) (domain.Transaction, error) {
	var t domain.Transaction
	err := s.runReadOperation(ctx, "get_transaction", func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT id, version, created_at, body FROM transactions WHERE id = $1`, id).
			Scan(&t.ID, &t.Version, &t.CreatedAt, &t.Body)
		if errors.Is(err, pgx.ErrNoRows) {
			return errs.Newf(errs.NotFound, "transaction %s not found", id)
		}
		return err
	})
	return t, err
}

func (s *Store) ListTransactions(ctx context.Context, filter domain.TransactionFilter, req page.Request) ([]domain.Transaction, error) {
	var result []domain.Transaction
	err := s.runReadOperation(ctx, "list_transactions", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT id, version, created_at, body FROM transactions
			 WHERE ($1::uuid IS NULL OR id < $1)
			   AND ($2::uuid IS NULL OR (body->>'ledger_id')::uuid = $2)
			   AND ($3::text IS NULL OR body->>'external_id' = $3)
			 ORDER BY id DESC LIMIT $4`,
			readAfterID(req), filter.LedgerID, filter.ExternalID, req.FetchLimit())
		if err != nil {
			return err
		}
		result, err = pgx.CollectRows(rows, scanTransaction)
		return err
	})
	return result, err
}

func (s *Store) GetHold(ctx context.Context, id ids.UUID) (domain.Hold, error) {
	var hold domain.Hold
	err := s.runReadOperation(ctx, "get_hold", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		hold, err = scanHold(tx.QueryRow(ctx, `SELECT `+holdColumns+` FROM holds WHERE id = $1`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return errs.Newf(errs.NotFound, "hold %s not found", id)
		}
		return err
	})
	return hold, err
}

func (s *Store) ListHolds(ctx context.Context, filter domain.HoldFilter, req page.Request) ([]domain.Hold, error) {
	var result []domain.Hold
	err := s.runReadOperation(ctx, "list_holds", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT `+holdColumns+` FROM holds
			 WHERE ($1::uuid IS NULL OR id < $1)
			   AND ($2::uuid IS NULL OR account_id = $2)
			   AND ($3::text IS NULL OR status = $3)
			   AND ($4::text IS NULL OR external_id = $4)
			 ORDER BY id DESC LIMIT $5`,
			readAfterID(req), filter.AccountID, filter.Status, filter.ExternalID, req.FetchLimit())
		if err != nil {
			return err
		}
		result, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Hold, error) { return scanHold(row) })
		return err
	})
	return result, err
}

func (s *Store) GetBalance(ctx context.Context, ref domain.BalanceRef, at *time.Time) (domain.Balance, error) {
	var balance domain.Balance
	err := s.runReadOperation(ctx, "get_balance", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		balance, err = scanBalance(tx.QueryRow(ctx,
			balanceSelect+` AND b.account_id = $2 AND b.asset_code = $3 AND b.balance_key = $4`,
			at, ref.AccountID, ref.Asset, ref.BalanceKey))
		if errors.Is(err, pgx.ErrNoRows) {
			return errs.Newf(errs.NotFound, "balance %s of account %s in %s not found", ref.BalanceKey, ref.AccountID, ref.Asset)
		}
		return err
	})
	return balance, err
}

func (s *Store) ListBalances(ctx context.Context, accountID ids.UUID, at *time.Time, req page.Request) ([]domain.Balance, error) {
	afterAsset, afterKey, err := readBalanceCursor(req)
	if err != nil {
		return nil, err
	}
	var result []domain.Balance
	err = s.runReadOperation(ctx, "list_balances", func(ctx context.Context, tx pgx.Tx) error {
		rows, queryErr := tx.Query(ctx,
			balanceSelect+` AND b.account_id = $2
			   AND ($3::text IS NULL OR (b.asset_code COLLATE "C", b.balance_key COLLATE "C") > ($3::text COLLATE "C", $4::text COLLATE "C"))
			 ORDER BY b.asset_code COLLATE "C", b.balance_key COLLATE "C" LIMIT $5`,
			at, accountID, afterAsset, afterKey, req.FetchLimit())
		if queryErr != nil {
			return queryErr
		}
		var collectErr error
		result, collectErr = pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Balance, error) { return scanBalance(row) })
		return collectErr
	})
	return result, err
}

func (s *Store) ListStatement(ctx context.Context, filter domain.StatementFilter, req page.Request) ([]domain.StatementEntry, error) {
	afterVersion, err := readStatementCursor(req)
	if err != nil {
		return nil, err
	}
	var result []domain.StatementEntry
	err = s.runReadOperation(ctx, "list_statement", func(ctx context.Context, tx pgx.Tx) error {
		rows, queryErr := tx.Query(ctx,
			`SELECT `+statementColumns+` FROM statement_entries e
			 LEFT JOIN transactions t ON t.id = e.transaction_id AND t.tenant_id = e.tenant_id
			 WHERE e.account_id = $1 AND e.asset_code = $2 AND e.balance_key = $3
			   AND e.version <= (SELECT b.version FROM balances b
			                     WHERE b.account_id = e.account_id AND b.asset_code = e.asset_code AND b.balance_key = e.balance_key)
			   AND ($4::timestamptz IS NULL OR e.created_at >= $4)
			   AND ($5::timestamptz IS NULL OR e.created_at < $5)
			   AND ($6::bigint IS NULL OR e.version < $6)
			 ORDER BY e.version DESC LIMIT $7`,
			filter.AccountID, filter.Asset, filter.BalanceKey, filter.From, filter.To, afterVersion, req.FetchLimit())
		if queryErr != nil {
			return queryErr
		}
		var collectErr error
		result, collectErr = pgx.CollectRows(rows, scanStatementEntry)
		return collectErr
	})
	return result, err
}

func scanTransaction(row pgx.CollectableRow) (domain.Transaction, error) {
	var t domain.Transaction
	err := row.Scan(&t.ID, &t.Version, &t.CreatedAt, &t.Body)
	return t, err
}

const holdColumns = `id, version, account_id, status, external_id, created_at, body`

func scanHold(row pgx.Row) (domain.Hold, error) {
	var h domain.Hold
	err := row.Scan(&h.ID, &h.Version, &h.AccountID, &h.Status, &h.ExternalID, &h.CreatedAt, &h.Body)
	return h, err
}

func readAfterID(req page.Request) any {
	if req.After == nil {
		return nil
	}
	return req.After.ID
}

func readBalanceCursor(req page.Request) (*string, *string, error) {
	if req.After == nil {
		return nil, nil, nil
	}
	asset, key, ok := strings.Cut(req.After.Key, domain.BalanceCursorSeparator)
	if !ok {
		return nil, nil, errs.New(errs.InvalidCursor, "the cursor is not valid for this request")
	}
	return &asset, &key, nil
}

func readStatementCursor(req page.Request) (*int64, error) {
	if req.After == nil {
		return nil, nil
	}
	version, err := strconv.ParseInt(req.After.Key, 10, 64)
	if err != nil {
		return nil, errs.New(errs.InvalidCursor, "the cursor is not valid for this request")
	}
	return &version, nil
}

func scanStatementEntry(row pgx.CollectableRow) (domain.StatementEntry, error) {
	var (
		e                               domain.StatementEntry
		groupID, reversalOf, reversedBy *ids.UUID
		reversedAmount                  *int64
	)
	err := row.Scan(&e.AccountID, &e.Asset, &e.BalanceKey, &e.Version, &e.EntryID, &e.TransactionID, &e.Kind,
		&e.Direction, &e.Amount, &e.BalanceBefore, &e.BalanceAfter, &e.Description, &e.CreatedAt,
		&groupID, &reversalOf, &reversedBy, &reversedAmount)
	for _, link := range []struct {
		dst *ids.UUID
		src *ids.UUID
	}{{&e.GroupID, groupID}, {&e.ReversalOf, reversalOf}, {&e.ReversedBy, reversedBy}} {
		if link.src != nil {
			*link.dst = *link.src
		}
	}
	if reversedAmount != nil {
		e.ReversedAmount = *reversedAmount
	}
	return e, err
}

func scanBalance(row pgx.Row) (domain.Balance, error) {
	var b domain.Balance
	err := row.Scan(&b.AccountID, &b.Asset, &b.BalanceKey, &b.Posted, &b.OnHold, &b.OverdraftLimit, &b.Version, &b.UpdatedAt)
	return b, err
}
