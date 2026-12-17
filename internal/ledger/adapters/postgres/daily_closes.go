package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/money"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
	pgstore "github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"

	"github.com/kumi-blocks/kura/internal/catalog/catalogapi"
	"github.com/kumi-blocks/kura/internal/ledger/closing"
	"github.com/kumi-blocks/kura/internal/ledger/contract"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/kura/internal/platform/eventactor"
)

const (
	DailyCloseAggregateType = "daily_close"
	DailyCloseBalancesV1    = "kura.daily_close.balances.v1"
	DailyCloseCompletedV1   = "kura.daily_close.completed.v1"
	DailyCloseTopicV1       = "kura.daily_close.v1"
	// DailyCloseBalancesPerEvent keeps each balances event well under the broker's message limit.
	DailyCloseBalancesPerEvent = 500

	setStatementTimeout = `SELECT set_config('statement_timeout', $1, true)`

	selectLastClosedDay = `SELECT max(day) FROM daily_closes WHERE ledger_id = $1`

	tryLockLedgerClose = `SELECT pg_try_advisory_xact_lock(hashtextextended('daily-close:' || $1::text || ':' || $2::text, 0))`

	countDayTransactions = `SELECT count(*) FROM transactions WHERE ledger_id = $1 AND created_at >= $2 AND created_at < $3`

	selectDayOperations = `SELECT o.account_id, o.asset_code, o.balance_key, o.balance_version,
    o.posted_before, o.posted_after, o.on_hold_before, o.on_hold_after
FROM operations o
JOIN transactions t ON t.id = o.transaction_id AND t.created_at = o.created_at
WHERE t.ledger_id = $1 AND t.created_at >= $2 AND t.created_at < $3
  AND o.created_at >= $2 AND o.created_at < $3`

	selectDayEntryTotals = `SELECT e.account_id, e.asset_code, e.balance_key, e.direction, t.type = 'noted', sum(e.amount)::bigint, count(*)
FROM entries e
JOIN transactions t ON t.id = e.transaction_id AND t.created_at = e.created_at
WHERE t.ledger_id = $1 AND t.created_at >= $2 AND t.created_at < $3
  AND e.created_at >= $2 AND e.created_at < $3
GROUP BY e.account_id, e.asset_code, e.balance_key, e.direction, t.type = 'noted'`

	selectPreviousCloses = `SELECT r.account_id, r.asset_code, r.balance_key, p.closing_posted, p.closing_on_hold
FROM unnest($2::uuid[], $3::text[], $4::text[]) AS r (account_id, asset_code, balance_key)
JOIN LATERAL (
    SELECT b.closing_posted, b.closing_on_hold FROM daily_close_balances b
    WHERE b.ledger_id = $1 AND b.account_id = r.account_id AND b.asset_code = r.asset_code
      AND b.balance_key = r.balance_key AND b.day < $5
    ORDER BY b.day DESC
    LIMIT 1
) p ON true`

	insertDailyClose = `INSERT INTO daily_closes (tenant_id, ledger_id, day, timezone, starts_at, ends_at, status,
    transactions_count, operations_count, balances_count, closed_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
ON CONFLICT (tenant_id, ledger_id, day) DO NOTHING`

	insertDailyCloseAssets = `INSERT INTO daily_close_assets (tenant_id, ledger_id, day, asset_code, debits, credits, noted_debits, noted_credits, entries_count)
SELECT $1, $2, $3, r.asset_code, r.debits, r.credits, r.noted_debits, r.noted_credits, r.entries_count
FROM unnest($4::text[], $5::bigint[], $6::bigint[], $7::bigint[], $8::bigint[], $9::bigint[])
    AS r (asset_code, debits, credits, noted_debits, noted_credits, entries_count)`

	insertDailyCloseBalances = `INSERT INTO daily_close_balances (tenant_id, ledger_id, day, account_id, asset_code, balance_key,
    opening_posted, opening_on_hold, closing_posted, closing_on_hold, debits, credits, first_version, last_version, operations_count)
SELECT $1, $2, $3, r.account_id, r.asset_code, r.balance_key, r.opening_posted, r.opening_on_hold, r.closing_posted,
    r.closing_on_hold, r.debits, r.credits, r.first_version, r.last_version, r.operations_count
FROM unnest($4::uuid[], $5::text[], $6::text[], $7::bigint[], $8::bigint[], $9::bigint[], $10::bigint[], $11::bigint[],
    $12::bigint[], $13::bigint[], $14::bigint[], $15::bigint[])
    AS r (account_id, asset_code, balance_key, opening_posted, opening_on_hold, closing_posted, closing_on_hold, debits, credits,
          first_version, last_version, operations_count)`

	insertDailyCloseDiscrepancy = `INSERT INTO daily_close_discrepancies (tenant_id, ledger_id, day, seq, "check", asset_code, account_id,
    balance_key, expected, actual, detail)
VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''), $7, $8, $9, $10, $11)`
)

var _ closing.Store = (*DailyCloseStore)(nil)

// DailyCloseStore closes the days of a tenant's ledgers from <base>_ledger, reading the ledgers and the accounts
// from <base>_catalog through the catalog's closing rules.
type DailyCloseStore struct {
	db      *pgstore.DB
	rules   catalogapi.ClosingRules
	timeout time.Duration
}

func NewDailyCloseStore(db *pgstore.DB, rules catalogapi.ClosingRules, timeout time.Duration) *DailyCloseStore {
	return &DailyCloseStore{db: db, rules: rules, timeout: timeout}
}

// RunInTx reads at REPEATABLE READ, so one close sees a single snapshot of the day, and bounds every statement by
// the close timeout.
func (s *DailyCloseStore) RunInTx(ctx context.Context, fn func(ctx context.Context, tx closing.Tx) error) error {
	tenant, err := tenancy.Require(ctx)
	if err != nil {
		return err
	}
	return s.db.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, setStatementTimeout, strconv.FormatInt(s.timeout.Milliseconds(), 10)); err != nil {
			return fmt.Errorf("postgres: set statement timeout: %w", err)
		}
		return fn(ctx, &closeTx{tx: tx, tenantID: tenant.ID, rules: s.rules})
	}, pgstore.WithIsolation(pgx.RepeatableRead))
}

type closeTx struct {
	tx       pgx.Tx
	tenantID ids.UUID
	rules    catalogapi.ClosingRules
}

func (c *closeTx) ListLedgers(ctx context.Context) (ledgers []closing.Ledger, err error) {
	ctx, span := startSpan(ctx, "postgres.list_closing_ledgers")
	defer func() { endSpan(span, err) }()

	calendars, err := c.rules.ListLedgerCalendars(ctx, c.tx)
	if err != nil {
		return nil, err
	}
	ledgers = make([]closing.Ledger, 0, len(calendars))
	for _, cal := range calendars {
		ledgers = append(ledgers, closing.Ledger{ID: cal.ID, Timezone: cal.Timezone, CreatedAt: cal.CreatedAt})
	}
	return ledgers, nil
}

func (c *closeTx) ReadLastClosedDay(ctx context.Context, ledgerID ids.UUID) (last *time.Time, err error) {
	ctx, span := startSpan(ctx, "postgres.read_last_closed_day")
	defer func() { endSpan(span, err) }()

	if err := c.tx.QueryRow(ctx, selectLastClosedDay, ledgerID).Scan(&last); err != nil {
		return nil, fmt.Errorf("postgres: read last closed day: %w", err)
	}
	return last, nil
}

func (c *closeTx) TryLockLedger(ctx context.Context, ledgerID ids.UUID) (locked bool, err error) {
	ctx, span := startSpan(ctx, "postgres.try_lock_ledger_close")
	defer func() { endSpan(span, err) }()

	if err := c.tx.QueryRow(ctx, tryLockLedgerClose, c.tenantID, ledgerID).Scan(&locked); err != nil {
		return false, fmt.Errorf("postgres: lock ledger close: %w", err)
	}
	return locked, nil
}

func (c *closeTx) ReadActivity(ctx context.Context, ledgerID ids.UUID, startsAt, endsAt time.Time) (activity closing.Activity, err error) {
	ctx, span := startSpan(ctx, "postgres.read_day_activity")
	defer func() { endSpan(span, err) }()

	if err = c.tx.QueryRow(ctx, countDayTransactions, ledgerID, startsAt, endsAt).Scan(&activity.TransactionsCount); err != nil {
		return closing.Activity{}, fmt.Errorf("postgres: count transactions: %w", err)
	}
	if activity.Operations, err = c.readOperations(ctx, ledgerID, startsAt, endsAt); err != nil {
		return closing.Activity{}, err
	}
	if activity.Entries, err = c.readEntryTotals(ctx, ledgerID, startsAt, endsAt); err != nil {
		return closing.Activity{}, err
	}
	return activity, nil
}

func (c *closeTx) readOperations(ctx context.Context, ledgerID ids.UUID, startsAt, endsAt time.Time) ([]closing.Operation, error) {
	rows, err := c.tx.Query(ctx, selectDayOperations, ledgerID, startsAt, endsAt)
	if err != nil {
		return nil, fmt.Errorf("postgres: read operations: %w", err)
	}
	operations, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (closing.Operation, error) {
		var (
			o     closing.Operation
			asset string
		)
		scanErr := row.Scan(&o.Ref.AccountID, &asset, &o.Ref.Key, &o.Version, &o.PostedBefore, &o.PostedAfter, &o.OnHoldBefore, &o.OnHoldAfter)
		o.Ref.Asset = money.Asset(asset)
		return o, scanErr
	})
	if err != nil {
		return nil, fmt.Errorf("postgres: read operations: %w", err)
	}
	return operations, nil
}

func (c *closeTx) readEntryTotals(ctx context.Context, ledgerID ids.UUID, startsAt, endsAt time.Time) ([]closing.EntryTotal, error) {
	rows, err := c.tx.Query(ctx, selectDayEntryTotals, ledgerID, startsAt, endsAt)
	if err != nil {
		return nil, fmt.Errorf("postgres: read entries: %w", err)
	}
	totals, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (closing.EntryTotal, error) {
		var (
			e                closing.EntryTotal
			asset, direction string
		)
		scanErr := row.Scan(&e.Ref.AccountID, &asset, &e.Ref.Key, &direction, &e.Noted, &e.Amount, &e.Count)
		e.Ref.Asset, e.Direction = money.Asset(asset), domain.Direction(direction)
		return e, scanErr
	})
	if err != nil {
		return nil, fmt.Errorf("postgres: read entries: %w", err)
	}
	if len(totals) == 0 {
		return totals, nil
	}
	accountIDs := make([]ids.UUID, 0, len(totals))
	for _, e := range totals {
		accountIDs = append(accountIDs, e.Ref.AccountID)
	}
	sides, err := c.rules.ReadNormalSides(ctx, c.tx, accountIDs)
	if err != nil {
		return nil, err
	}
	for i := range totals {
		side, ok := sides[totals[i].Ref.AccountID]
		if !ok {
			return nil, fmt.Errorf("postgres: account %s of an entry is missing", totals[i].Ref.AccountID)
		}
		totals[i].NormalSide = domain.Direction(side)
	}
	return totals, nil
}

func (c *closeTx) ReadPreviousCloses(ctx context.Context, ledgerID ids.UUID, day time.Time, refs []domain.BalanceRef) (closings []closing.Closing, err error) {
	ctx, span := startSpan(ctx, "postgres.read_previous_closes")
	defer func() { endSpan(span, err) }()

	if len(refs) == 0 {
		return nil, nil
	}
	accountIDs, assets, keys := make([]ids.UUID, 0, len(refs)), make([]string, 0, len(refs)), make([]string, 0, len(refs))
	for _, ref := range refs {
		accountIDs, assets, keys = append(accountIDs, ref.AccountID), append(assets, string(ref.Asset)), append(keys, ref.Key)
	}
	rows, err := c.tx.Query(ctx, selectPreviousCloses, ledgerID, accountIDs, assets, keys, day)
	if err != nil {
		return nil, fmt.Errorf("postgres: read previous closes: %w", err)
	}
	closings, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (closing.Closing, error) {
		var (
			p     closing.Closing
			asset string
		)
		scanErr := row.Scan(&p.Ref.AccountID, &asset, &p.Ref.Key, &p.Posted, &p.OnHold)
		p.Ref.Asset = money.Asset(asset)
		return p, scanErr
	})
	if err != nil {
		return nil, fmt.Errorf("postgres: read previous closes: %w", err)
	}
	return closings, nil
}

func (c *closeTx) SaveDailyClose(ctx context.Context, r closing.Report) (saved bool, err error) {
	ctx, span := startSpan(ctx, "postgres.save_daily_close")
	defer func() { endSpan(span, err) }()

	tag, err := c.tx.Exec(ctx, insertDailyClose, c.tenantID, r.LedgerID, r.Day, r.Timezone, r.StartsAt, r.EndsAt, string(r.Status),
		r.TransactionsCount, r.OperationsCount, int64(len(r.Balances)), r.ClosedAt)
	if err != nil {
		return false, fmt.Errorf("postgres: insert daily close: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	if err := c.insertAssets(ctx, r); err != nil {
		return false, err
	}
	if err := c.insertBalances(ctx, r); err != nil {
		return false, err
	}
	if err := c.insertDiscrepancies(ctx, r); err != nil {
		return false, err
	}
	return true, nil
}

func (c *closeTx) insertAssets(ctx context.Context, r closing.Report) error {
	if len(r.Assets) == 0 {
		return nil
	}
	n := len(r.Assets)
	codes := make([]string, 0, n)
	debits, credits, notedDebits, notedCredits, counts := make([]int64, 0, n), make([]int64, 0, n), make([]int64, 0, n), make([]int64, 0, n), make([]int64, 0, n)
	for _, a := range r.Assets {
		codes = append(codes, string(a.Asset))
		debits, credits = append(debits, a.Debits), append(credits, a.Credits)
		notedDebits, notedCredits = append(notedDebits, a.NotedDebits), append(notedCredits, a.NotedCredits)
		counts = append(counts, a.EntriesCount)
	}
	if _, err := c.tx.Exec(ctx, insertDailyCloseAssets, c.tenantID, r.LedgerID, r.Day,
		codes, debits, credits, notedDebits, notedCredits, counts); err != nil {
		return fmt.Errorf("postgres: insert daily close assets: %w", err)
	}
	return nil
}

func (c *closeTx) insertBalances(ctx context.Context, r closing.Report) error {
	if len(r.Balances) == 0 {
		return nil
	}
	n := len(r.Balances)
	accountIDs := make([]ids.UUID, 0, n)
	assets, keys := make([]string, 0, n), make([]string, 0, n)
	columns := make([][]int64, 9)
	for i := range columns {
		columns[i] = make([]int64, 0, n)
	}
	for _, b := range r.Balances {
		accountIDs, assets, keys = append(accountIDs, b.Ref.AccountID), append(assets, string(b.Ref.Asset)), append(keys, b.Ref.Key)
		for i, value := range []int64{b.OpeningPosted, b.OpeningOnHold, b.ClosingPosted, b.ClosingOnHold, b.Debits, b.Credits,
			b.FirstVersion, b.LastVersion, b.OperationsCount} {
			columns[i] = append(columns[i], value)
		}
	}
	args := []any{c.tenantID, r.LedgerID, r.Day, accountIDs, assets, keys}
	for _, column := range columns {
		args = append(args, column)
	}
	if _, err := c.tx.Exec(ctx, insertDailyCloseBalances, args...); err != nil {
		return fmt.Errorf("postgres: insert daily close balances: %w", err)
	}
	return nil
}

func (c *closeTx) insertDiscrepancies(ctx context.Context, r closing.Report) error {
	if len(r.Discrepancies) == 0 {
		return nil
	}
	batch := &pgx.Batch{}
	for seq, d := range r.Discrepancies {
		var (
			accountID  *ids.UUID
			balanceKey *string
		)
		if d.Ref != nil {
			accountID, balanceKey = &d.Ref.AccountID, &d.Ref.Key
		}
		batch.Queue(insertDailyCloseDiscrepancy, c.tenantID, r.LedgerID, r.Day, int64(seq), string(d.Check), string(d.Asset),
			accountID, balanceKey, d.Expected, d.Actual, d.Detail)
	}
	if err := c.tx.SendBatch(ctx, batch).Close(); err != nil {
		return fmt.Errorf("postgres: insert daily close discrepancies: %w", err)
	}
	return nil
}

// PublishDailyClose writes the balances events and then the completed event, all keyed by ledger and day so
// that they land on one partition in this order.
func (c *closeTx) PublishDailyClose(ctx context.Context, r closing.Report) (err error) {
	ctx, span := startSpan(ctx, "postgres.write_outbox")
	defer func() { endSpan(span, err) }()

	aggregateID := r.LedgerID.String() + ":" + closing.FormatDay(r.Day)
	headers, err := eventactor.BuildHeaders(ctx)
	if err != nil {
		return fmt.Errorf("postgres: build event headers: %w", err)
	}
	parts := contract.ToDailyCloseBalanceParts(r, DailyCloseBalancesPerEvent)
	messages := make([]outbox.Message, 0, len(parts)+1)
	for _, part := range parts {
		payload, encodeErr := json.Marshal(part)
		if encodeErr != nil {
			return fmt.Errorf("postgres: encode event: %w", encodeErr)
		}
		messages = append(messages, outbox.Message{
			AggregateType: DailyCloseAggregateType, AggregateID: aggregateID, AggregateVersion: int64(part.Part),
			EventType: DailyCloseBalancesV1, Topic: DailyCloseTopicV1, Headers: headers, Payload: payload, CreatedAt: r.ClosedAt,
		})
	}
	payload, err := json.Marshal(contract.DailyCloseCompleted{DailyClose: contract.ToDailyClose(r), Parts: len(parts)})
	if err != nil {
		return fmt.Errorf("postgres: encode event: %w", err)
	}
	messages = append(messages, outbox.Message{
		AggregateType: DailyCloseAggregateType, AggregateID: aggregateID, AggregateVersion: int64(len(parts) + 1),
		EventType: DailyCloseCompletedV1, Topic: DailyCloseTopicV1, Headers: headers, Payload: payload, CreatedAt: r.ClosedAt,
	})
	if err := outbox.Write(ctx, c.tx, messages...); err != nil {
		return fmt.Errorf("postgres: write outbox: %w", err)
	}
	return nil
}
