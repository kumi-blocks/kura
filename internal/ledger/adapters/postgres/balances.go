package postgres

import (
	"context"
	"fmt"
	"slices"

	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/money"
)

const (
	lockBalances = `SELECT b.account_id, b.asset_code, b.balance_key, b.posted, b.on_hold, b.version, k.overdraft_limit
FROM balances b
JOIN balance_keys k
  ON k.account_id = b.account_id AND k.asset_code = b.asset_code AND k.key = b.balance_key AND k.tenant_id = b.tenant_id
WHERE (b.account_id, b.asset_code, b.balance_key) IN (
    SELECT * FROM unnest($1::uuid[], $2::text[], $3::text[])
)
ORDER BY b.account_id, b.asset_code COLLATE "C", b.balance_key COLLATE "C"
FOR UPDATE OF b`

	insertBalanceKeys = `INSERT INTO balance_keys (id, tenant_id, account_id, asset_code, key)
SELECT r.id, $1, r.account_id, r.asset_code, r.key
FROM unnest($2::uuid[], $3::uuid[], $4::text[], $5::text[]) AS r (id, account_id, asset_code, key)
ON CONFLICT (account_id, asset_code, key, tenant_id) DO NOTHING`

	insertBalances = `INSERT INTO balances (account_id, asset_code, balance_key, tenant_id)
SELECT r.account_id, r.asset_code, r.key, $1
FROM unnest($2::uuid[], $3::text[], $4::text[]) AS r (account_id, asset_code, key)
ON CONFLICT (account_id, asset_code, balance_key, tenant_id) DO NOTHING`
)

func (p *postingTx) CheckAssetsExist(ctx context.Context, assets []money.Asset) error {
	codes := make([]string, 0, len(assets))
	for _, asset := range assets {
		codes = append(codes, string(asset))
	}
	return p.rules.CheckAssetsExist(ctx, p.tx, codes)
}

func (p *postingTx) LoadPostingAccounts(ctx context.Context, ledgerID ids.UUID, accountIDs []ids.UUID) (map[ids.UUID]domain.PostingAccount, error) {
	found, err := p.rules.LockPostingAccounts(ctx, p.tx, ledgerID, accountIDs)
	if err != nil {
		return nil, err
	}
	accounts := make(map[ids.UUID]domain.PostingAccount, len(found))
	for id, a := range found {
		accounts[id] = domain.PostingAccount{
			ID:             a.ID,
			NormalSide:     domain.Direction(a.NormalSide),
			Status:         domain.PostingAccountStatus(a.Status),
			AllowOverdraft: a.AllowOverdraft,
		}
	}
	return accounts, nil
}

func (p *postingTx) LockBalances(ctx context.Context, refs []domain.BalanceRef) (balances []domain.Balance, err error) {
	ctx, span := startSpan(ctx, "postgres.lock_balances")
	defer func() { endSpan(span, err) }()

	balances, err = p.selectBalancesForUpdate(ctx, refs)
	if err != nil {
		return nil, err
	}
	missing := listMissingRefs(refs, balances)
	if len(missing) == 0 {
		return balances, nil
	}
	if err = p.createBalances(ctx, missing); err != nil {
		return nil, err
	}
	balances, err = p.selectBalancesForUpdate(ctx, refs)
	if err != nil {
		return nil, err
	}
	if missing = listMissingRefs(refs, balances); len(missing) > 0 {
		return nil, fmt.Errorf("postgres: balance %v not found after creation", missing[0])
	}
	return balances, nil
}

func (p *postingTx) selectBalancesForUpdate(ctx context.Context, refs []domain.BalanceRef) ([]domain.Balance, error) {
	accountIDs, assets, keys := splitRefs(refs)
	rows, err := p.tx.Query(ctx, lockBalances, accountIDs, assets, keys)
	if err != nil {
		return nil, fmt.Errorf("postgres: lock balances: %w", err)
	}
	defer rows.Close()
	balances := make([]domain.Balance, 0, len(refs))
	for rows.Next() {
		var (
			b     domain.Balance
			asset string
		)
		if err := rows.Scan(&b.Ref.AccountID, &asset, &b.Ref.Key, &b.Posted, &b.OnHold, &b.Version, &b.OverdraftLimit); err != nil {
			return nil, fmt.Errorf("postgres: read balance: %w", err)
		}
		b.Ref.Asset = money.Asset(asset)
		balances = append(balances, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("postgres: lock balances: %w", err)
	}
	return balances, nil
}

func (p *postingTx) createBalances(ctx context.Context, refs []domain.BalanceRef) error {
	accountIDs, assets, keys := splitRefs(refs)
	keyIDs := make([]ids.UUID, 0, len(refs))
	for range refs {
		keyIDs = append(keyIDs, ids.NewV7())
	}
	if _, err := p.tx.Exec(ctx, insertBalanceKeys, p.tenantID, keyIDs, accountIDs, assets, keys); err != nil {
		return fmt.Errorf("postgres: create balance keys: %w", err)
	}
	if _, err := p.tx.Exec(ctx, insertBalances, p.tenantID, accountIDs, assets, keys); err != nil {
		return fmt.Errorf("postgres: create balances: %w", err)
	}
	return nil
}

func listMissingRefs(refs []domain.BalanceRef, balances []domain.Balance) []domain.BalanceRef {
	var missing []domain.BalanceRef
	for _, ref := range refs {
		if !slices.ContainsFunc(balances, func(b domain.Balance) bool { return b.Ref == ref }) {
			missing = append(missing, ref)
		}
	}
	slices.SortFunc(missing, domain.CompareBalanceRefs)
	return missing
}

func splitRefs(refs []domain.BalanceRef) ([]ids.UUID, []string, []string) {
	accountIDs := make([]ids.UUID, 0, len(refs))
	assets := make([]string, 0, len(refs))
	keys := make([]string, 0, len(refs))
	for _, ref := range refs {
		accountIDs = append(accountIDs, ref.AccountID)
		assets = append(assets, string(ref.Asset))
		keys = append(keys, ref.Key)
	}
	return accountIDs, assets, keys
}
