//go:build integration

package invariants

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

type balanceRow struct {
	account, asset, key string
	posted, version     int64
}

type operationRow struct {
	account, asset, key         string
	before, after, onHold, vers int64
}

const (
	queryUnbalancedTransactions = `SELECT transaction_id::text, asset_code,
    sum(CASE direction WHEN 'debit' THEN amount ELSE -amount END)
FROM entries
GROUP BY transaction_id, asset_code
HAVING sum(CASE direction WHEN 'debit' THEN amount ELSE -amount END) <> 0`

	queryBalancesAgainstEntries = `SELECT b.account_id::text, b.asset_code, b.balance_key, b.posted,
    COALESCE(sum(CASE WHEN e.direction = a.normal_side THEN e.amount ELSE -e.amount END), 0)
FROM balances b
JOIN accounts a ON a.id = b.account_id
LEFT JOIN (entries e JOIN transactions t ON t.id = e.transaction_id AND t.created_at = e.created_at AND t.type <> 'noted')
    ON e.account_id = b.account_id AND e.asset_code = b.asset_code AND e.balance_key = b.balance_key
GROUP BY b.account_id, b.asset_code, b.balance_key, b.posted
HAVING b.posted <> COALESCE(sum(CASE WHEN e.direction = a.normal_side THEN e.amount ELSE -e.amount END), 0)`

	queryNegativeWithoutOverdraft = `SELECT last.account_id::text, last.asset_code, last.posted_after, last.on_hold_after,
    a.allow_overdraft, k.overdraft_limit
FROM (
    SELECT DISTINCT ON (transaction_id, account_id, asset_code, balance_key) *
    FROM operations
    ORDER BY transaction_id, account_id, asset_code, balance_key, balance_version DESC
) last
JOIN accounts a ON a.id = last.account_id
JOIN balance_keys k ON k.account_id = last.account_id AND k.asset_code = last.asset_code AND k.key = last.balance_key`

	queryConservation = `SELECT b.asset_code, sum(CASE a.normal_side WHEN 'credit' THEN b.posted ELSE -b.posted END)
FROM balances b
JOIN accounts a ON a.id = b.account_id
GROUP BY b.asset_code
HAVING sum(CASE a.normal_side WHEN 'credit' THEN b.posted ELSE -b.posted END) <> 0`

	queryIdempotentTransactions = `SELECT (SELECT count(*) FROM transactions WHERE type IN ('posting', 'hold_commit', 'reversal', 'noted')),
    (SELECT count(*) FROM idempotency_keys
     WHERE (operation = 'POST /v1/transactions' AND response_status = 201)
        OR (operation = 'POST /v1/holds/{hold_id}/commit' AND response_status = 200)
        OR (operation = 'POST /v1/transactions/{transaction_id}/reversal' AND response_status = 201))`
)

func checkInvariants(t *testing.T, tenant tenancy.Tenant) {
	t.Helper()
	var violations []string
	err := appDB.InTx(tenancy.WithTenant(context.Background(), tenant), func(ctx context.Context, tx pgx.Tx) error {
		var err error
		violations, err = collectViolations(ctx, tx)
		return err
	})
	if err != nil {
		t.Fatalf("check invariants: %v", err)
	}
	for _, v := range violations {
		t.Errorf("invariant violated: %s", v)
	}
}

func collectViolations(ctx context.Context, tx pgx.Tx) ([]string, error) {
	var violations []string
	checks := slices.Concat([]func(context.Context, pgx.Tx) ([]string, error){
		checkZeroSumPerAsset,
		checkBalancesMatchEntries,
		checkOperationChains,
		checkNoForbiddenOverdraft,
		checkConservation,
		checkOneTransactionPerKey,
	}, holdChecks, reversalChecks)
	for _, check := range checks {
		found, err := check(ctx, tx)
		if err != nil {
			return nil, err
		}
		violations = append(violations, found...)
	}
	return violations, nil
}

func checkZeroSumPerAsset(ctx context.Context, tx pgx.Tx) ([]string, error) {
	return collectRows(ctx, tx, queryUnbalancedTransactions, func(rows pgx.Rows) (string, error) {
		var transaction, asset string
		var sum int64
		err := rows.Scan(&transaction, &asset, &sum)
		return fmt.Sprintf("transaction %s: %s legs sum to %d", transaction, asset, sum), err
	})
}

func checkBalancesMatchEntries(ctx context.Context, tx pgx.Tx) ([]string, error) {
	return collectRows(ctx, tx, queryBalancesAgainstEntries, func(rows pgx.Rows) (string, error) {
		var account, asset, key string
		var posted, sum int64
		err := rows.Scan(&account, &asset, &key, &posted, &sum)
		return fmt.Sprintf("balance %s/%s/%s is %d but its entries sum to %d", account, asset, key, posted, sum), err
	})
}

func checkOperationChains(ctx context.Context, tx pgx.Tx) ([]string, error) {
	balances, err := readBalanceRows(ctx, tx)
	if err != nil {
		return nil, err
	}
	last, violations, err := walkOperations(ctx, tx)
	if err != nil {
		return nil, err
	}
	for id, b := range balances {
		o, seen := last[id]
		switch {
		case !seen && (b.posted != 0 || b.version != 0):
			violations = append(violations, fmt.Sprintf("balance %s is %d at version %d without operations", id, b.posted, b.version))
		case seen && (o.after != b.posted || o.vers != b.version):
			violations = append(violations, fmt.Sprintf("balance %s is %d at version %d, operations end at %d version %d", id, b.posted, b.version, o.after, o.vers))
		}
	}
	return violations, nil
}

func readBalanceRows(ctx context.Context, tx pgx.Tx) (map[string]balanceRow, error) {
	rows, err := tx.Query(ctx, `SELECT account_id::text, asset_code, balance_key, posted, version FROM balances`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	balances := map[string]balanceRow{}
	for rows.Next() {
		var b balanceRow
		if scanErr := rows.Scan(&b.account, &b.asset, &b.key, &b.posted, &b.version); scanErr != nil {
			return nil, scanErr
		}
		balances[b.account+"/"+b.asset+"/"+b.key] = b
	}
	return balances, rows.Err()
}

func walkOperations(ctx context.Context, tx pgx.Tx) (map[string]operationRow, []string, error) {
	rows, err := tx.Query(ctx, `SELECT account_id::text, asset_code, balance_key, posted_before, posted_after, on_hold_after, balance_version
FROM operations ORDER BY account_id, asset_code, balance_key, balance_version`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var violations []string
	last := map[string]operationRow{}
	for rows.Next() {
		var o operationRow
		if scanErr := rows.Scan(&o.account, &o.asset, &o.key, &o.before, &o.after, &o.onHold, &o.vers); scanErr != nil {
			return nil, nil, scanErr
		}
		id := o.account + "/" + o.asset + "/" + o.key
		if violation := describeChainBreak(id, last, o); violation != "" {
			violations = append(violations, violation)
		}
		last[id] = o
	}
	return last, violations, rows.Err()
}

func describeChainBreak(id string, last map[string]operationRow, o operationRow) string {
	previous, seen := last[id]
	switch {
	case !seen && (o.vers != 1 || o.before != 0):
		return fmt.Sprintf("balance %s starts at version %d with %d", id, o.vers, o.before)
	case seen && o.vers != previous.vers+1:
		return fmt.Sprintf("balance %s jumps from version %d to %d", id, previous.vers, o.vers)
	case seen && o.before != previous.after:
		return fmt.Sprintf("balance %s version %d starts at %d, previous ended at %d", id, o.vers, o.before, previous.after)
	}
	return ""
}

func checkNoForbiddenOverdraft(ctx context.Context, tx pgx.Tx) ([]string, error) {
	return collectRows(ctx, tx, queryNegativeWithoutOverdraft, func(rows pgx.Rows) (string, error) {
		var account, asset string
		var posted, onHold int64
		var allow bool
		var limit *int64
		if err := rows.Scan(&account, &asset, &posted, &onHold, &allow, &limit); err != nil {
			return "", err
		}
		available := posted - onHold
		switch {
		case !allow && available < 0:
			return fmt.Sprintf("account %s without overdraft has %d %s available", account, available, asset), nil
		case allow && limit != nil && available < -*limit:
			return fmt.Sprintf("account %s has %d %s available, beyond its %d limit", account, available, asset, *limit), nil
		}
		return "", nil
	})
}

func checkConservation(ctx context.Context, tx pgx.Tx) ([]string, error) {
	return collectRows(ctx, tx, queryConservation, func(rows pgx.Rows) (string, error) {
		var asset string
		var sum int64
		err := rows.Scan(&asset, &sum)
		return fmt.Sprintf("%s balances do not net to zero: %d", asset, sum), err
	})
}

func checkOneTransactionPerKey(ctx context.Context, tx pgx.Tx) ([]string, error) {
	var transactions, keys int64
	if err := tx.QueryRow(ctx, queryIdempotentTransactions).Scan(&transactions, &keys); err != nil {
		return nil, err
	}
	if transactions != keys {
		return []string{fmt.Sprintf("%d transactions for %d successful idempotency keys", transactions, keys)}, nil
	}
	return nil, nil
}

func collectRows(ctx context.Context, tx pgx.Tx, query string, describe func(pgx.Rows) (string, error)) ([]string, error) {
	rows, err := tx.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		description, err := describe(rows)
		if err != nil {
			return nil, err
		}
		if description != "" {
			out = append(out, description)
		}
	}
	return out, rows.Err()
}
