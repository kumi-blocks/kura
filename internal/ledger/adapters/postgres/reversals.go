package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/money"
)

const (
	lockReversal = `SELECT pg_advisory_xact_lock(hashtextextended('kura.reversal ' || $1 || ' ' || $2, 0))`

	selectTransaction = `SELECT id, ledger_id, type, coalesce(external_id, ''), description, coalesce(route_code, ''),
    coalesce(route_version, 0), hold_id, reversal_of, group_id, scheduled_transaction_id, metadata, version, created_at
FROM transactions
WHERE id = $1`

	selectEntries = `SELECT e.id, e.seq, e.account_id, e.kind, e.direction, e.amount, e.asset_code, e.balance_key,
    coalesce(o.posted_before, 0), coalesce(o.posted_after, 0), coalesce(o.on_hold_before, 0), coalesce(o.on_hold_after, 0),
    coalesce(o.balance_version, 0)
FROM entries e
LEFT JOIN operations o ON o.entry_id = e.id AND o.created_at = e.created_at
WHERE e.transaction_id = $1 AND e.created_at = $2
ORDER BY e.seq`

	selectReversalEntries = `SELECT r.id, e.account_id, e.asset_code, e.balance_key, e.direction, e.amount
FROM transactions r
JOIN entries e ON e.transaction_id = r.id AND e.created_at = r.created_at
WHERE r.reversal_of = $1
ORDER BY r.created_at, r.id, e.seq`
)

func (p *postingTx) LockReversal(ctx context.Context, transactionID ids.UUID) (err error) {
	ctx, span := startSpan(ctx, "postgres.lock_reversal")
	defer func() { endSpan(span, err) }()

	if _, err := p.tx.Exec(ctx, lockReversal, p.tenantID.String(), transactionID.String()); err != nil {
		return fmt.Errorf("postgres: lock reversal: %w", err)
	}
	return nil
}

func (p *postingTx) LoadTransaction(ctx context.Context, transactionID ids.UUID) (t domain.Transaction, err error) {
	ctx, span := startSpan(ctx, "postgres.load_transaction")
	defer func() { endSpan(span, err) }()

	var (
		kind                                                string
		metadata                                            []byte
		holdID, reversalOf, groupID, scheduledTransactionID *ids.UUID
	)
	err = p.tx.QueryRow(ctx, selectTransaction, transactionID).Scan(&t.ID, &t.LedgerID, &kind, &t.ExternalID, &t.Description,
		&t.RouteCode, &t.RouteVersion, &holdID, &reversalOf, &groupID, &scheduledTransactionID, &metadata, &t.Version, &t.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Transaction{}, errs.Newf(errs.NotFound, "Transaction %s does not exist.", transactionID)
	}
	if err != nil {
		return domain.Transaction{}, fmt.Errorf("postgres: load transaction: %w", err)
	}
	t.Type = domain.TransactionType(kind)
	t.HoldID, t.ReversalOf, t.GroupID = readOptionalID(holdID), readOptionalID(reversalOf), readOptionalID(groupID)
	t.ScheduledTransactionID = readOptionalID(scheduledTransactionID)
	if err = json.Unmarshal(metadata, &t.Metadata); err != nil {
		return domain.Transaction{}, fmt.Errorf("postgres: decode transaction metadata: %w", err)
	}
	if len(t.Metadata) == 0 {
		t.Metadata = nil
	}
	if t.Entries, err = p.loadEntries(ctx, t); err != nil {
		return domain.Transaction{}, err
	}
	reversals, err := p.loadReversals(ctx, transactionID)
	if err != nil {
		return domain.Transaction{}, err
	}
	for _, reversal := range reversals {
		t = t.MarkReversed(reversal)
	}
	return t, nil
}

func readOptionalID(id *ids.UUID) ids.UUID {
	if id == nil {
		return ids.Nil
	}
	return *id
}

func (p *postingTx) loadEntries(ctx context.Context, t domain.Transaction) ([]domain.Entry, error) {
	rows, err := p.tx.Query(ctx, selectEntries, t.ID, t.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("postgres: load entries: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Entry, error) {
		var (
			e                      domain.Entry
			seq                    int16
			kind, direction, asset string
		)
		if err := row.Scan(&e.ID, &seq, &e.AccountID, &kind, &direction, &e.Amount, &asset, &e.BalanceKey,
			&e.BalanceBefore, &e.BalanceAfter, &e.OnHoldBefore, &e.OnHoldAfter, &e.Version); err != nil {
			return domain.Entry{}, fmt.Errorf("postgres: scan entry: %w", err)
		}
		e.Seq = int(seq)
		e.Kind = domain.EntryKind(kind)
		e.Direction = domain.Direction(direction)
		e.Asset = money.Asset(asset)
		return e, nil
	})
}

func (p *postingTx) loadReversals(ctx context.Context, originalID ids.UUID) ([]domain.Transaction, error) {
	rows, err := p.tx.Query(ctx, selectReversalEntries, originalID)
	if err != nil {
		return nil, fmt.Errorf("postgres: load reversals: %w", err)
	}
	defer rows.Close()
	var reversals []domain.Transaction
	for rows.Next() {
		var (
			reversalID       ids.UUID
			e                domain.Entry
			asset, direction string
		)
		if err := rows.Scan(&reversalID, &e.AccountID, &asset, &e.BalanceKey, &direction, &e.Amount); err != nil {
			return nil, fmt.Errorf("postgres: scan reversal entry: %w", err)
		}
		e.Asset, e.Direction = money.Asset(asset), domain.Direction(direction)
		if n := len(reversals); n == 0 || reversals[n-1].ID != reversalID {
			reversals = append(reversals, domain.Transaction{ID: reversalID})
		}
		last := &reversals[len(reversals)-1]
		last.Entries = append(last.Entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("postgres: load reversals: %w", err)
	}
	return reversals, nil
}
