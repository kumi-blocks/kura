package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"

	"github.com/kumi-blocks/kura/internal/ledger/contract"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/kura/internal/platform/eventactor"
)

const (
	TransactionAggregateType = "transaction"
	TransactionCreatedV1     = "kura.transaction.created.v1"
	TransactionReversedV1    = "kura.transaction.reversed.v1"
	TransactionTopicV1       = "kura.transaction.v1"
	insertTransaction        = `INSERT INTO transactions (id, created_at, tenant_id, ledger_id, type, external_id, description, route_code, metadata, version, hold_id, reversal_of, group_id, route_version,
    scheduled_transaction_id)
VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''), $7, NULLIF($8, ''), $9, $10, $11, $12, $13, NULLIF($14, 0), $15)`
	insertExternalID = `INSERT INTO transaction_external_ids (tenant_id, external_id, transaction_id)
VALUES ($1, $2, $3)
ON CONFLICT (tenant_id, external_id) DO NOTHING`
	insertEntries = `INSERT INTO entries (id, created_at, tenant_id, transaction_id, seq, account_id, asset_code, balance_key, direction, amount, kind)
SELECT r.id, $1, $2, $3, r.seq, r.account_id, r.asset_code, r.balance_key, r.direction, r.amount, r.kind
FROM unnest($4::uuid[], $5::smallint[], $6::uuid[], $7::text[], $8::text[], $9::text[], $10::bigint[], $11::text[])
    AS r (id, seq, account_id, asset_code, balance_key, direction, amount, kind)`
	insertOperations = `INSERT INTO operations (id, created_at, tenant_id, transaction_id, entry_id, account_id, asset_code, balance_key,
    posted_before, posted_after, on_hold_before, on_hold_after, balance_version)
SELECT r.id, $1, $2, $3, r.entry_id, r.account_id, r.asset_code, r.balance_key,
    r.posted_before, r.posted_after, r.on_hold_before, r.on_hold_after, r.balance_version
FROM unnest($4::uuid[], $5::uuid[], $6::uuid[], $7::text[], $8::text[], $9::bigint[], $10::bigint[], $11::bigint[], $12::bigint[], $13::bigint[])
    AS r (id, entry_id, account_id, asset_code, balance_key, posted_before, posted_after, on_hold_before, on_hold_after, balance_version)`
	insertBalanceChange = `INSERT INTO operations (id, created_at, tenant_id, transaction_id, account_id, asset_code, balance_key,
    posted_before, posted_after, on_hold_before, on_hold_after, balance_version)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8, $9, $10, $11)`
	updateBalance = `UPDATE balances
SET posted = $4, on_hold = $5, version = $6, updated_at = now()
WHERE account_id = $1 AND asset_code = $2 AND balance_key = $3 AND version = $7`
)

func (p *postingTx) SaveTransaction(ctx context.Context, t domain.Transaction, balances []domain.Balance) (err error) {
	ctx, span := startSpan(ctx, "postgres.save_transaction")
	defer func() { endSpan(span, err) }()

	metadata, err := json.Marshal(nonNilMetadata(t.Metadata))
	if err != nil {
		return fmt.Errorf("postgres: encode metadata: %w", err)
	}
	if _, err := p.tx.Exec(ctx, insertTransaction, t.ID, t.CreatedAt, p.tenantID, t.LedgerID, string(t.Type),
		t.ExternalID, t.Description, t.RouteCode, metadata, t.Version, toNullableID(t.HoldID), toNullableID(t.ReversalOf), toNullableID(t.GroupID), t.RouteVersion,
		toNullableID(t.ScheduledTransactionID)); err != nil {
		return fmt.Errorf("postgres: insert transaction: %w", err)
	}
	if err := p.claimExternalID(ctx, t); err != nil {
		return err
	}
	if err := p.insertEntriesAndOperations(ctx, t); err != nil {
		return err
	}
	if err := p.insertBalanceChanges(ctx, t); err != nil {
		return err
	}
	return p.updateBalances(ctx, t, balances)
}

func (p *postingTx) claimExternalID(ctx context.Context, t domain.Transaction) error {
	if t.ExternalID == "" {
		return nil
	}
	tag, err := p.tx.Exec(ctx, insertExternalID, p.tenantID, t.ExternalID, t.ID)
	if err != nil {
		return fmt.Errorf("postgres: insert external id: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return errs.Newf(domain.ErrAlreadyExists, "external_id %s is already in use.", t.ExternalID)
	}
	return nil
}

func (p *postingTx) insertEntriesAndOperations(ctx context.Context, t domain.Transaction) error {
	if len(t.Entries) == 0 {
		return nil
	}
	n := len(t.Entries)
	var (
		entryIDs, accountIDs, operationIDs = make([]ids.UUID, 0, n), make([]ids.UUID, 0, n), make([]ids.UUID, 0, n)
		seqs                               = make([]int16, 0, n)
		assets, keys, directions, kinds    = make([]string, 0, n), make([]string, 0, n), make([]string, 0, n), make([]string, 0, n)
		amounts, before, after, ver        = make([]int64, 0, n), make([]int64, 0, n), make([]int64, 0, n), make([]int64, 0, n)
		holdsBefore, holdsAfter            = make([]int64, 0, n), make([]int64, 0, n)
	)
	for _, e := range t.Entries {
		entryIDs = append(entryIDs, e.ID)
		operationIDs = append(operationIDs, ids.NewV7())
		accountIDs = append(accountIDs, e.AccountID)
		seqs = append(seqs, int16(e.Seq)) //nolint:gosec // the contract limits the legs to 100 and the fees to 20
		assets = append(assets, string(e.Asset))
		keys = append(keys, e.BalanceKey)
		directions = append(directions, string(e.Direction))
		kinds = append(kinds, string(e.Kind))
		amounts = append(amounts, e.Amount)
		before = append(before, e.BalanceBefore)
		after = append(after, e.BalanceAfter)
		holdsBefore = append(holdsBefore, e.OnHoldBefore)
		holdsAfter = append(holdsAfter, e.OnHoldAfter)
		ver = append(ver, e.Version)
	}
	if _, err := p.tx.Exec(ctx, insertEntries, t.CreatedAt, p.tenantID, t.ID,
		entryIDs, seqs, accountIDs, assets, keys, directions, amounts, kinds); err != nil {
		return fmt.Errorf("postgres: insert entries: %w", err)
	}
	if t.Type == domain.TransactionTypeNoted {
		return nil
	}
	if _, err := p.tx.Exec(ctx, insertOperations, t.CreatedAt, p.tenantID, t.ID,
		operationIDs, entryIDs, accountIDs, assets, keys, before, after, holdsBefore, holdsAfter, ver); err != nil {
		return fmt.Errorf("postgres: insert operations: %w", err)
	}
	return nil
}

func (p *postingTx) insertBalanceChanges(ctx context.Context, t domain.Transaction) error {
	for _, c := range t.BalanceChanges {
		if _, err := p.tx.Exec(ctx, insertBalanceChange, ids.NewV7(), t.CreatedAt, p.tenantID, t.ID,
			c.Ref.AccountID, string(c.Ref.Asset), c.Ref.Key, c.Posted, c.OnHoldBefore, c.OnHoldAfter, c.Version); err != nil {
			return fmt.Errorf("postgres: insert operation: %w", err)
		}
	}
	return nil
}

func (p *postingTx) updateBalances(ctx context.Context, t domain.Transaction, balances []domain.Balance) error {
	changesPerBalance := map[domain.BalanceRef]int64{}
	for _, e := range t.Entries {
		changesPerBalance[domain.BalanceRef{AccountID: e.AccountID, Asset: e.Asset, Key: e.BalanceKey}]++
	}
	for _, c := range t.BalanceChanges {
		changesPerBalance[c.Ref]++
	}
	batch := &pgx.Batch{}
	for _, b := range balances {
		batch.Queue(updateBalance, b.Ref.AccountID, string(b.Ref.Asset), b.Ref.Key, b.Posted, b.OnHold, b.Version, b.Version-changesPerBalance[b.Ref])
	}
	results := p.tx.SendBatch(ctx, batch)
	for _, b := range balances {
		tag, err := results.Exec()
		if err != nil {
			_ = results.Close()
			return fmt.Errorf("postgres: update balance: %w", err)
		}
		if tag.RowsAffected() != 1 {
			_ = results.Close()
			return fmt.Errorf("postgres: balance %v changed while locked", b.Ref)
		}
	}
	if err := results.Close(); err != nil {
		return fmt.Errorf("postgres: update balances: %w", err)
	}
	return nil
}

func (p *postingTx) PublishTransactionCreated(ctx context.Context, t domain.Transaction) error {
	return p.publishTransactionEvent(ctx, TransactionCreatedV1, t)
}

func (p *postingTx) PublishTransactionReversed(ctx context.Context, original domain.Transaction) error {
	return p.publishTransactionEvent(ctx, TransactionReversedV1, original)
}

func (p *postingTx) publishTransactionEvent(ctx context.Context, eventType string, t domain.Transaction) (err error) {
	ctx, span := startSpan(ctx, "postgres.write_outbox")
	defer func() { endSpan(span, err) }()

	payload, err := json.Marshal(contract.ToTransaction(t))
	if err != nil {
		return fmt.Errorf("postgres: encode event: %w", err)
	}
	headers, err := eventactor.BuildHeaders(ctx)
	if err != nil {
		return fmt.Errorf("postgres: build event headers: %w", err)
	}
	if err := outbox.Write(ctx, p.tx, outbox.Message{
		AggregateType:    TransactionAggregateType,
		AggregateID:      t.ID.String(),
		AggregateVersion: t.Version,
		EventType:        eventType,
		Topic:            TransactionTopicV1,
		Headers:          headers,
		Payload:          payload,
		CreatedAt:        t.CreatedAt,
	}); err != nil {
		return fmt.Errorf("postgres: write outbox: %w", err)
	}
	return nil
}

func toNullableID(id ids.UUID) any {
	if id.IsNil() {
		return nil
	}
	return id
}

func nonNilMetadata(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}
