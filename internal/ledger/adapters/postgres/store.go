package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/kura/internal/catalog/catalogapi"
	"github.com/kumi-blocks/kura/internal/fees/feesapi"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	pgstore "github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const (
	instrumentationName         = "github.com/kumi-blocks/kura/internal/ledger/adapters/postgres"
	DefaultIdempotencyRetention = 7 * 24 * time.Hour
)

var _ domain.PostingStore = (*Store)(nil)

type Store struct {
	db        *pgstore.DB
	rules     catalogapi.PostingRules
	fees      feesapi.Schedule
	retention time.Duration
	txOptions []pgstore.TxOption
}

func NewStore(db *pgstore.DB, rules catalogapi.PostingRules, fees feesapi.Schedule, retention time.Duration, txOptions ...pgstore.TxOption) *Store {
	return &Store{db: db, rules: rules, fees: fees, retention: retention, txOptions: txOptions}
}

func (s *Store) RunInTx(ctx context.Context, fn func(ctx context.Context, tx domain.PostingTx) error) error {
	tenant, err := tenancy.Require(ctx)
	if err != nil {
		return err
	}
	return s.db.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return fn(ctx, &postingTx{tx: tx, tenantID: tenant.ID, rules: s.rules, fees: s.fees, retention: s.retention})
	}, s.txOptions...)
}

type postingTx struct {
	tx        pgx.Tx
	tenantID  ids.UUID
	rules     catalogapi.PostingRules
	fees      feesapi.Schedule
	retention time.Duration
}

var _ domain.PostingTx = (*postingTx)(nil)

func (p *postingTx) RunInSavepoint(ctx context.Context, fn func(ctx context.Context) error) error {
	savepoint, err := p.tx.Begin(ctx)
	if err != nil {
		return fmt.Errorf("postgres: savepoint: %w", err)
	}
	if err := fn(ctx); err != nil {
		if rbErr := savepoint.Rollback(ctx); rbErr != nil {
			return errors.Join(err, fmt.Errorf("postgres: rollback to savepoint: %w", rbErr))
		}
		return err
	}
	if err := savepoint.Commit(ctx); err != nil {
		return fmt.Errorf("postgres: release savepoint: %w", err)
	}
	return nil
}

func (p *postingTx) CheckLedgerExists(ctx context.Context, ledgerID ids.UUID) error {
	return p.rules.CheckLedgerExists(ctx, p.tx, ledgerID)
}

func (p *postingTx) LoadRoute(ctx context.Context, ledgerID ids.UUID, code string, version int64) (catalogapi.Route, error) {
	return p.rules.LoadRoute(ctx, p.tx, ledgerID, code, version)
}

func (p *postingTx) AssessFees(ctx context.Context, charge feesapi.Charge) (feesapi.Assessment, error) {
	return p.fees.AssessFees(ctx, p.tx, charge)
}

func (p *postingTx) ChargeFees(ctx context.Context, charge feesapi.Charge) (feesapi.Assessment, error) {
	return p.fees.ChargeFees(ctx, p.tx, charge)
}

func startSpan(ctx context.Context, name string) (context.Context, trace.Span) {
	return otel.Tracer(instrumentationName).Start(ctx, name)
}

func endSpan(span trace.Span, err error) {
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
