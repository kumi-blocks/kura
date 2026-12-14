//go:build integration

package invariants

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

const (
	queryOverReversed = `WITH reversed AS (
    SELECT r.reversal_of AS original_id, e.account_id, e.asset_code, e.balance_key,
        CASE e.direction WHEN 'debit' THEN 'credit' ELSE 'debit' END AS direction, sum(e.amount) AS amount
    FROM transactions r
    JOIN entries e ON e.transaction_id = r.id AND e.created_at = r.created_at
    WHERE r.type = 'reversal'
    GROUP BY 1, 2, 3, 4, 5
), original AS (
    SELECT e.transaction_id AS original_id, e.account_id, e.asset_code, e.balance_key, e.direction, sum(e.amount) AS amount
    FROM entries e
    WHERE e.transaction_id IN (SELECT reversal_of FROM transactions WHERE type = 'reversal')
    GROUP BY 1, 2, 3, 4, 5
)
SELECT rv.original_id::text, rv.account_id::text, rv.asset_code, rv.direction, rv.amount, coalesce(o.amount, 0)
FROM reversed rv
LEFT JOIN original o USING (original_id, account_id, asset_code, balance_key, direction)
WHERE rv.amount > coalesce(o.amount, 0)`

	queryBadReversalTargets = `SELECT r.id::text, coalesce(o.type, 'missing')
FROM transactions r
LEFT JOIN transactions o ON o.id = r.reversal_of
WHERE r.type = 'reversal' AND (r.reversal_of IS NULL OR o.id IS NULL OR o.type NOT IN ('posting', 'hold_commit')
    OR r.group_id IS DISTINCT FROM o.group_id)`

	queryNotedWithOperations = `SELECT DISTINCT t.id::text
FROM transactions t
JOIN operations o ON o.transaction_id = t.id AND o.created_at = t.created_at
WHERE t.type = 'noted'`
)

var reversalChecks = []func(context.Context, pgx.Tx) ([]string, error){
	checkReversalsWithinOriginal,
	checkReversalTargets,
	checkNotedMovesNothing,
}

func checkReversalsWithinOriginal(ctx context.Context, tx pgx.Tx) ([]string, error) {
	return collectRows(ctx, tx, queryOverReversed, func(rows pgx.Rows) (string, error) {
		var original, account, asset, direction string
		var reversed, posted int64
		err := rows.Scan(&original, &account, &asset, &direction, &reversed, &posted)
		return fmt.Sprintf("transaction %s: %s %s on %s reversed %d of %d", original, direction, asset, account, reversed, posted), err
	})
}

func checkReversalTargets(ctx context.Context, tx pgx.Tx) ([]string, error) {
	return collectRows(ctx, tx, queryBadReversalTargets, func(rows pgx.Rows) (string, error) {
		var reversal, target string
		err := rows.Scan(&reversal, &target)
		return fmt.Sprintf("reversal %s points to a %s transaction or left its group", reversal, target), err
	})
}

func checkNotedMovesNothing(ctx context.Context, tx pgx.Tx) ([]string, error) {
	return collectRows(ctx, tx, queryNotedWithOperations, func(rows pgx.Rows) (string, error) {
		var transaction string
		err := rows.Scan(&transaction)
		return fmt.Sprintf("noted transaction %s changed a balance", transaction), err
	})
}
