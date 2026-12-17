package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/kumi-blocks/kura/internal/catalog/catalogapi"
	"github.com/kumi-blocks/kura/internal/catalog/domain"
)

const (
	selectLedgerExists = `SELECT EXISTS (SELECT 1 FROM ledgers WHERE id = $1)`

	selectAssetCodes = `SELECT code FROM assets WHERE code = ANY($1)`

	selectPostingAccounts = `SELECT id, normal_side, status, allow_overdraft, holder_id
FROM accounts
WHERE ledger_id = $1 AND id = ANY($2)
ORDER BY id
FOR SHARE`
)

var _ catalogapi.PostingRules = PostingRules{}

type PostingRules struct{}

func NewPostingRules() PostingRules {
	return PostingRules{}
}

func (PostingRules) CheckLedgerExists(ctx context.Context, tx pgx.Tx, ledgerID ids.UUID) (err error) {
	ctx, span := tracer.Start(ctx, "postgres.check_ledger", trace.WithSpanKind(trace.SpanKindClient))
	defer func() { endPostingSpan(span, err) }()

	var exists bool
	if err := tx.QueryRow(ctx, selectLedgerExists, ledgerID).Scan(&exists); err != nil {
		return fmt.Errorf("postgres: check ledger: %w", err)
	}
	if !exists {
		return errs.Newf(domain.ErrUnknownLedger, "ledger %s does not exist.", ledgerID)
	}
	return nil
}

func (PostingRules) CheckAssetsExist(ctx context.Context, tx pgx.Tx, codes []string) (err error) {
	ctx, span := tracer.Start(ctx, "postgres.check_assets", trace.WithSpanKind(trace.SpanKindClient))
	defer func() { endPostingSpan(span, err) }()

	rows, err := tx.Query(ctx, selectAssetCodes, codes)
	if err != nil {
		return fmt.Errorf("postgres: read assets: %w", err)
	}
	defer rows.Close()
	found := map[string]bool{}
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			return fmt.Errorf("postgres: read asset: %w", err)
		}
		found[code] = true
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("postgres: read assets: %w", err)
	}
	for _, code := range codes {
		if !found[code] {
			return errs.Newf(domain.ErrUnknownAsset, "asset %s does not exist.", code)
		}
	}
	return nil
}

func (PostingRules) LockPostingAccounts(ctx context.Context, tx pgx.Tx, ledgerID ids.UUID, accountIDs []ids.UUID) (accounts map[ids.UUID]catalogapi.PostingAccount, err error) {
	ctx, span := tracer.Start(ctx, "postgres.load_posting_accounts", trace.WithSpanKind(trace.SpanKindClient))
	defer func() { endPostingSpan(span, err) }()

	rows, err := tx.Query(ctx, selectPostingAccounts, ledgerID, accountIDs)
	if err != nil {
		return nil, fmt.Errorf("postgres: read accounts: %w", err)
	}
	defer rows.Close()
	accounts = make(map[ids.UUID]catalogapi.PostingAccount, len(accountIDs))
	for rows.Next() {
		var a catalogapi.PostingAccount
		if err := rows.Scan(&a.ID, &a.NormalSide, &a.Status, &a.AllowOverdraft, &a.HolderID); err != nil {
			return nil, fmt.Errorf("postgres: read account: %w", err)
		}
		accounts[a.ID] = a
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("postgres: read accounts: %w", err)
	}
	return accounts, nil
}

func (PostingRules) LoadRoute(ctx context.Context, tx pgx.Tx, ledgerID ids.UUID, code string, version int64) (route catalogapi.Route, err error) {
	ctx, span := tracer.Start(ctx, "postgres.load_route", trace.WithSpanKind(trace.SpanKindClient))
	defer func() { endPostingSpan(span, err) }()

	latest, err := scanRoute(tx.QueryRow(ctx, selectLatestRoute, ledgerID, code))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return catalogapi.Route{}, errs.Newf(domain.ErrUnknownRoute, "route %s does not exist in this ledger.", code)
	case err != nil:
		return catalogapi.Route{}, fmt.Errorf("postgres: read route: %w", err)
	case version == 0 || version == latest.Version:
		return latest, nil
	}
	pinned, err := scanRoute(tx.QueryRow(ctx, selectRouteVersion, ledgerID, code, version))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return catalogapi.Route{}, errs.Newf(domain.ErrUnknownRoute, "route %s has no version %d in this ledger.", code, version)
	case err != nil:
		return catalogapi.Route{}, fmt.Errorf("postgres: read route version: %w", err)
	}
	pinned.Status = latest.Status
	return pinned, nil
}

func endPostingSpan(span trace.Span, err error) {
	defer span.End()
	if err == nil {
		return
	}
	if e, ok := errs.As(err); ok && e.Definition().Status < 500 {
		return
	}
	span.RecordError(err)
	span.SetStatus(codes.Error, err.Error())
}
