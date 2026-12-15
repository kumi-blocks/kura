//go:build integration

package invariants

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

const (
	queryOnHoldAgainstPendingHolds = `SELECT b.account_id::text, b.asset_code, b.balance_key, b.on_hold, coalesce(sum(h.amount), 0)
FROM balances b
LEFT JOIN holds h ON h.account_id = b.account_id AND h.asset_code = b.asset_code AND h.balance_key = b.balance_key AND h.status = 'pending'
GROUP BY b.account_id, b.asset_code, b.balance_key, b.on_hold
HAVING b.on_hold <> coalesce(sum(h.amount), 0)`

	queryCommitsAgainstHolds = `SELECT h.id::text, h.amount, h.committed_amount, coalesce(sum(e.amount), 0)
FROM holds h
JOIN accounts a ON a.id = h.account_id
JOIN transactions t ON t.id = h.transaction_id AND t.type = 'hold_commit'
LEFT JOIN entries e ON e.transaction_id = t.id AND e.account_id = h.account_id AND e.asset_code = h.asset_code
    AND e.balance_key = h.balance_key AND e.direction <> a.normal_side
WHERE h.status = 'committed'
GROUP BY h.id, h.amount, h.committed_amount
HAVING h.committed_amount <> coalesce(sum(e.amount), 0) OR coalesce(sum(e.amount), 0) > h.amount`

	querySettlementsPerHold = `SELECT h.id::text, h.status,
    count(t.id) FILTER (WHERE t.type = 'hold'),
    count(t.id) FILTER (WHERE t.type = 'hold_commit'),
    count(t.id) FILTER (WHERE t.type = 'hold_cancel')
FROM holds h
LEFT JOIN transactions t ON t.hold_id = h.id
GROUP BY h.id, h.status`

	queryCancelReasons = `SELECT id::text, status, coalesce(cancel_reason, '-'), expires_at IS NOT NULL AND settled_at < expires_at
FROM holds
WHERE (status = 'canceled') <> (cancel_reason IS NOT NULL)
    OR (cancel_reason = 'expired' AND (expires_at IS NULL OR settled_at < expires_at))`

	queryOnHoldChains = `SELECT account_id::text || '/' || asset_code || '/' || balance_key, on_hold_before, on_hold_after, balance_version
FROM operations ORDER BY account_id, asset_code, balance_key, balance_version`
)

var holdChecks = []func(context.Context, pgx.Tx) ([]string, error){
	checkOnHoldMatchesPendingHolds,
	checkCommitsWithinHolds,
	checkOneSettlementPerHold,
	checkOnHoldChains,
	checkCancelReasons,
}

func checkOnHoldMatchesPendingHolds(ctx context.Context, tx pgx.Tx) ([]string, error) {
	return collectRows(ctx, tx, queryOnHoldAgainstPendingHolds, func(rows pgx.Rows) (string, error) {
		var account, asset, key string
		var onHold, pending int64
		err := rows.Scan(&account, &asset, &key, &onHold, &pending)
		return fmt.Sprintf("balance %s/%s/%s has %d on hold but its pending holds sum to %d", account, asset, key, onHold, pending), err
	})
}

func checkCommitsWithinHolds(ctx context.Context, tx pgx.Tx) ([]string, error) {
	return collectRows(ctx, tx, queryCommitsAgainstHolds, func(rows pgx.Rows) (string, error) {
		var hold string
		var amount, committed, taken int64
		err := rows.Scan(&hold, &amount, &committed, &taken)
		return fmt.Sprintf("hold %s of %d records %d committed, its commit takes %d", hold, amount, committed, taken), err
	})
}

func checkOneSettlementPerHold(ctx context.Context, tx pgx.Tx) ([]string, error) {
	return collectRows(ctx, tx, querySettlementsPerHold, func(rows pgx.Rows) (string, error) {
		var hold, status string
		var created, commits, cancels int64
		if err := rows.Scan(&hold, &status, &created, &commits, &cancels); err != nil {
			return "", err
		}
		want := map[string][2]int64{"pending": {0, 0}, "committed": {1, 0}, "canceled": {0, 1}}[status]
		if created != 1 || commits != want[0] || cancels != want[1] {
			return fmt.Sprintf("hold %s is %s with %d creations, %d commits and %d cancels", hold, status, created, commits, cancels), nil
		}
		return "", nil
	})
}

func checkCancelReasons(ctx context.Context, tx pgx.Tx) ([]string, error) {
	return collectRows(ctx, tx, queryCancelReasons, func(rows pgx.Rows) (string, error) {
		var hold, status, reason string
		var early bool
		err := rows.Scan(&hold, &status, &reason, &early)
		if early {
			return fmt.Sprintf("hold %s expired before its deadline", hold), err
		}
		return fmt.Sprintf("hold %s is %s with cancel_reason %s", hold, status, reason), err
	})
}

func checkOnHoldChains(ctx context.Context, tx pgx.Tx) ([]string, error) {
	balances := map[string]int64{}
	rows, err := tx.Query(ctx, `SELECT account_id::text || '/' || asset_code || '/' || balance_key, on_hold FROM balances`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var onHold int64
		if scanErr := rows.Scan(&id, &onHold); scanErr != nil {
			rows.Close()
			return nil, scanErr
		}
		balances[id] = onHold
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	last := map[string]int64{}
	violations, err := collectRows(ctx, tx, queryOnHoldChains, func(rows pgx.Rows) (string, error) {
		var id string
		var before, after, version int64
		if scanErr := rows.Scan(&id, &before, &after, &version); scanErr != nil {
			return "", scanErr
		}
		previous := last[id]
		last[id] = after
		if before != previous {
			return fmt.Sprintf("balance %s version %d starts with %d on hold, previous ended at %d", id, version, before, previous), nil
		}
		return "", nil
	})
	if err != nil {
		return nil, err
	}
	for id, onHold := range balances {
		if last[id] != onHold {
			violations = append(violations, fmt.Sprintf("balance %s has %d on hold, operations end at %d", id, onHold, last[id]))
		}
	}
	return violations, nil
}
