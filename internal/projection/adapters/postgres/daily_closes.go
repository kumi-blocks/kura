package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/page"

	"github.com/kumi-blocks/kura/internal/projection/domain"
)

var _ domain.DailyCloseReadModel = (*Store)(nil)

const (
	dayLayout = "2006-01-02"

	ensureDailyClose = `INSERT INTO daily_closes (ledger_id, day, tenant_id)
VALUES ($1, $2, current_setting('kumi.tenant_id')::uuid)
ON CONFLICT DO NOTHING`

	lockDailyClose = `SELECT 1 FROM daily_closes WHERE ledger_id = $1 AND day = $2 FOR UPDATE`

	saveDailyCloseSummary = `UPDATE daily_closes SET parts = $3, body = $4, projected_at = now()
WHERE ledger_id = $1 AND day = $2 AND body IS NULL`

	insertDailyClosePart = `INSERT INTO daily_close_parts (ledger_id, day, part, tenant_id)
VALUES ($1, $2, $3, current_setting('kumi.tenant_id')::uuid)
ON CONFLICT DO NOTHING`

	insertDailyCloseBalances = `INSERT INTO daily_close_balances (ledger_id, day, account_id, asset_code, balance_key, tenant_id, body)
SELECT $1, $2, r.account_id, r.asset_code, r.balance_key, current_setting('kumi.tenant_id')::uuid, r.body
FROM unnest($3::uuid[], $4::text[], $5::text[], $6::jsonb[]) AS r (account_id, asset_code, balance_key, body)
ON CONFLICT DO NOTHING`

	completeDailyClose = `UPDATE daily_closes c SET complete = true, projected_at = now()
WHERE c.ledger_id = $1 AND c.day = $2 AND NOT c.complete AND c.body IS NOT NULL
  AND c.parts = (SELECT count(*) FROM daily_close_parts p WHERE p.ledger_id = c.ledger_id AND p.day = c.day)`

	selectDailyClose = `SELECT ledger_id, day, parts, body FROM daily_closes WHERE ledger_id = $1 AND day = $2 AND complete`

	selectDailyClosePage = `SELECT ledger_id, day, parts, body FROM daily_closes
WHERE ledger_id = $1 AND complete
  AND ($2::date IS NULL OR day >= $2)
  AND ($3::date IS NULL OR day <= $3)
  AND ($4::date IS NULL OR day < $4)
ORDER BY day DESC LIMIT $5`

	selectDailyCloseBalancePage = `SELECT account_id, asset_code, balance_key, body FROM daily_close_balances
WHERE ledger_id = $1 AND day = $2
  AND ($3::uuid IS NULL OR account_id = $3)
  AND ($4::text IS NULL OR asset_code = $4)
  AND ($5::uuid IS NULL OR (account_id, asset_code COLLATE "C", balance_key COLLATE "C") > ($5::uuid, $6::text COLLATE "C", $7::text COLLATE "C"))
ORDER BY account_id, asset_code COLLATE "C", balance_key COLLATE "C" LIMIT $8`
)

// SaveDailyClose stores the summary of a close once and shows the close if every part is already in.
func (s *Store) SaveDailyClose(ctx context.Context, summary domain.DailyClose) error {
	return s.runOperation(ctx, "save_daily_close", func(ctx context.Context, tx pgx.Tx) error {
		if err := lockDailyCloseRow(ctx, tx, summary.LedgerID, summary.Day); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, saveDailyCloseSummary, summary.LedgerID, summary.Day, summary.Parts, summary.Body); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, completeDailyClose, summary.LedgerID, summary.Day)
		return err
	})
}

// SaveDailyCloseBalances stores one part of the balances of a close once and shows the close if it was the last
// thing missing.
func (s *Store) SaveDailyCloseBalances(ctx context.Context, part domain.DailyCloseBalancesPart) error {
	return s.runOperation(ctx, "save_daily_close_balances", func(ctx context.Context, tx pgx.Tx) error {
		if err := lockDailyCloseRow(ctx, tx, part.LedgerID, part.Day); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, insertDailyClosePart, part.LedgerID, part.Day, part.Part)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		n := len(part.Balances)
		accountIDs := make([]ids.UUID, 0, n)
		assets, keys, bodies := make([]string, 0, n), make([]string, 0, n), make([]string, 0, n)
		for _, b := range part.Balances {
			accountIDs, assets, keys = append(accountIDs, b.AccountID), append(assets, b.Asset), append(keys, b.BalanceKey)
			bodies = append(bodies, string(b.Body))
		}
		if _, err = tx.Exec(ctx, insertDailyCloseBalances, part.LedgerID, part.Day, accountIDs, assets, keys, bodies); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, completeDailyClose, part.LedgerID, part.Day)
		return err
	})
}

// lockDailyCloseRow makes the summary and the parts of one close apply one at a time, so the last one to
// arrive sees all the others.
func lockDailyCloseRow(ctx context.Context, tx pgx.Tx, ledgerID ids.UUID, day time.Time) error {
	if _, err := tx.Exec(ctx, ensureDailyClose, ledgerID, day); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, lockDailyClose, ledgerID, day)
	return err
}

func (s *Store) GetDailyClose(ctx context.Context, ledgerID ids.UUID, day time.Time) (domain.DailyClose, error) {
	var summary domain.DailyClose
	err := s.runReadOperation(ctx, "get_daily_close", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, selectDailyClose, ledgerID, day)
		if err != nil {
			return err
		}
		summary, err = pgx.CollectExactlyOneRow(rows, scanDailyClose)
		if errors.Is(err, pgx.ErrNoRows) {
			return errs.Newf(errs.NotFound, "daily close of %s for ledger %s not found", day.Format(dayLayout), ledgerID)
		}
		return err
	})
	return summary, err
}

func (s *Store) ListDailyCloses(ctx context.Context, filter domain.DailyCloseFilter, req page.Request) ([]domain.DailyClose, error) {
	before, err := readDayCursor(req)
	if err != nil {
		return nil, err
	}
	var result []domain.DailyClose
	err = s.runReadOperation(ctx, "list_daily_closes", func(ctx context.Context, tx pgx.Tx) error {
		rows, queryErr := tx.Query(ctx, selectDailyClosePage, filter.LedgerID, filter.From, filter.To, before, req.FetchLimit())
		if queryErr != nil {
			return queryErr
		}
		var collectErr error
		result, collectErr = pgx.CollectRows(rows, scanDailyClose)
		return collectErr
	})
	return result, err
}

func (s *Store) ListDailyCloseBalances(ctx context.Context, filter domain.DailyCloseBalanceFilter, req page.Request) ([]domain.DailyCloseBalance, error) {
	afterAsset, afterKey, err := readBalanceCursor(req)
	if err != nil {
		return nil, err
	}
	var afterAccount *ids.UUID
	if req.After != nil {
		afterAccount = &req.After.ID
	}
	var result []domain.DailyCloseBalance
	err = s.runReadOperation(ctx, "list_daily_close_balances", func(ctx context.Context, tx pgx.Tx) error {
		rows, queryErr := tx.Query(ctx, selectDailyCloseBalancePage, filter.LedgerID, filter.Day, filter.AccountID, filter.Asset,
			afterAccount, afterAsset, afterKey, req.FetchLimit())
		if queryErr != nil {
			return queryErr
		}
		var collectErr error
		result, collectErr = pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.DailyCloseBalance, error) {
			var b domain.DailyCloseBalance
			scanErr := row.Scan(&b.AccountID, &b.Asset, &b.BalanceKey, &b.Body)
			return b, scanErr
		})
		return collectErr
	})
	return result, err
}

func scanDailyClose(row pgx.CollectableRow) (domain.DailyClose, error) {
	var c domain.DailyClose
	err := row.Scan(&c.LedgerID, &c.Day, &c.Parts, &c.Body)
	return c, err
}

func readDayCursor(req page.Request) (*time.Time, error) {
	if req.After == nil {
		return nil, nil
	}
	day, err := time.Parse(dayLayout, req.After.Key)
	if err != nil {
		return nil, errs.New(errs.InvalidCursor, "the cursor is not valid for this request")
	}
	return &day, nil
}
