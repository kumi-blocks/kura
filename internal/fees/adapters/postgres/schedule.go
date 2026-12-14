package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-labs/kumi-core/go/ids"
	"go.opentelemetry.io/otel/trace"

	"github.com/kumi-labs/core-kura/internal/catalog/catalogapi"
	"github.com/kumi-labs/core-kura/internal/fees/domain"
	"github.com/kumi-labs/core-kura/internal/fees/feesapi"
)

const (
	insertFeeUsage = `INSERT INTO fee_usage (tenant_id, ledger_id, route_code, account_id, month)
SELECT current_setting('kumi.tenant_id')::uuid, $1, $2, account_id, $4
FROM unnest($3::uuid[]) AS account_id
ON CONFLICT DO NOTHING`

	selectFeeUsage = `SELECT account_id, used FROM fee_usage
WHERE ledger_id = $1 AND route_code = $2 AND account_id = ANY($3) AND month = $4
ORDER BY account_id`

	updateFeeUsage = `UPDATE fee_usage SET used = used + 1
WHERE ledger_id = $1 AND route_code = $2 AND account_id = ANY($3) AND month = $4`
)

// Schedule implements feesapi.Schedule on the caller's pgx.Tx, so the fee legs and the usage
// count commit or roll back with the posting.
type Schedule struct {
	rules catalogapi.PostingRules
}

var _ feesapi.Schedule = Schedule{}

func NewSchedule(rules catalogapi.PostingRules) Schedule {
	return Schedule{rules: rules}
}

func (s Schedule) AssessFees(ctx context.Context, tx pgx.Tx, charge feesapi.Charge) (feesapi.Assessment, error) {
	return s.assess(ctx, tx, charge, false)
}

func (s Schedule) ChargeFees(ctx context.Context, tx pgx.Tx, charge feesapi.Charge) (feesapi.Assessment, error) {
	return s.assess(ctx, tx, charge, true)
}

func (s Schedule) assess(ctx context.Context, tx pgx.Tx, charge feesapi.Charge, record bool) (out feesapi.Assessment, err error) {
	ctx, span := tracer.Start(ctx, "postgres.assess_fees", trace.WithSpanKind(trace.SpanKindClient))
	defer func() {
		endSpan(span, "assess_fees", err)
		span.End()
	}()

	pkg, found, err := readLatestFeePackage(ctx, tx, charge.LedgerID, charge.RouteCode, "")
	if err != nil || !found || !pkg.IsActive() {
		return feesapi.Assessment{}, err
	}
	debitIDs, err := pkg.ListDebitAccountIDs(charge.Accounts)
	if err != nil {
		return feesapi.Assessment{}, err
	}
	payers, err := s.loadPayers(ctx, tx, pkg, debitIDs, charge, record)
	if err != nil {
		return feesapi.Assessment{}, err
	}
	assessment, err := pkg.Assess(charge.Amount, charge.Accounts, payers)
	if err != nil {
		return feesapi.Assessment{}, err
	}
	if record && len(assessment.Counted) > 0 {
		if _, err := tx.Exec(ctx, updateFeeUsage, charge.LedgerID, charge.RouteCode, assessment.Counted, domain.StartMonth(charge.At)); err != nil {
			return feesapi.Assessment{}, fmt.Errorf("postgres: count fee usage: %w", err)
		}
	}
	return toAssessment(assessment), nil
}

func (s Schedule) loadPayers(ctx context.Context, tx pgx.Tx, pkg domain.FeePackage, debitIDs []ids.UUID, charge feesapi.Charge, record bool) (map[ids.UUID]domain.Payer, error) {
	accounts, err := s.rules.LockPostingAccounts(ctx, tx, charge.LedgerID, debitIDs)
	if err != nil {
		return nil, err
	}
	payers := make(map[ids.UUID]domain.Payer, len(debitIDs))
	for _, accountID := range debitIDs {
		payer := domain.Payer{AccountID: accountID}
		if account, ok := accounts[accountID]; ok && account.HolderID != nil {
			payer.HolderID = *account.HolderID
		}
		payers[accountID] = payer
	}
	if !pkg.CountsUsage() {
		return payers, nil
	}
	used, err := readUsage(ctx, tx, charge, debitIDs, record)
	if err != nil {
		return nil, err
	}
	for accountID, count := range used {
		payer := payers[accountID]
		payer.UsedThisMonth = count
		payers[accountID] = payer
	}
	return payers, nil
}

func readUsage(ctx context.Context, tx pgx.Tx, charge feesapi.Charge, debitIDs []ids.UUID, lock bool) (map[ids.UUID]int64, error) {
	month := domain.StartMonth(charge.At)
	query := selectFeeUsage
	if lock {
		if _, err := tx.Exec(ctx, insertFeeUsage, charge.LedgerID, charge.RouteCode, debitIDs, month); err != nil {
			return nil, fmt.Errorf("postgres: create fee usage: %w", err)
		}
		query += " FOR UPDATE"
	}
	rows, err := tx.Query(ctx, query, charge.LedgerID, charge.RouteCode, debitIDs, month)
	if err != nil {
		return nil, fmt.Errorf("postgres: read fee usage: %w", err)
	}
	defer rows.Close()
	used := make(map[ids.UUID]int64, len(debitIDs))
	for rows.Next() {
		var (
			accountID ids.UUID
			count     int64
		)
		if err := rows.Scan(&accountID, &count); err != nil {
			return nil, fmt.Errorf("postgres: read fee usage: %w", err)
		}
		used[accountID] = count
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("postgres: read fee usage: %w", err)
	}
	return used, nil
}

func toAssessment(a domain.Assessment) feesapi.Assessment {
	out := feesapi.Assessment{Version: a.Version, Legs: make([]feesapi.Leg, 0, len(a.Legs))}
	for _, leg := range a.Legs {
		out.Legs = append(out.Legs, feesapi.Leg(leg))
	}
	return out
}
