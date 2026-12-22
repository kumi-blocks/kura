package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	pgstore "github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/kumi-blocks/kura/internal/catalog/domain"
	"github.com/kumi-blocks/kura/internal/idempotency"
	idempotencypg "github.com/kumi-blocks/kura/internal/idempotency/postgres"
)

const (
	instrumentationName = "github.com/kumi-blocks/kura/internal/catalog/adapters/postgres"

	codeUniqueViolation     = "23505"
	codeForeignKeyViolation = "23503"
)

var tracer = otel.Tracer(instrumentationName)

type txKey struct{}

type Store struct {
	db *pgstore.DB
}

var (
	_ domain.CatalogUnitOfWork     = (*Store)(nil)
	_ idempotency.Store            = (*Store)(nil)
	_ domain.CatalogEventRecorder  = (*Store)(nil)
	_ domain.LedgerRepository      = (*Store)(nil)
	_ domain.AssetRepository       = (*Store)(nil)
	_ domain.AccountRepository     = (*Store)(nil)
	_ domain.AccountHoldingsReader = (*Store)(nil)
	_ domain.BalanceKeyRepository  = (*Store)(nil)
	_ domain.RouteRepository       = (*Store)(nil)
)

func NewStore(db *pgstore.DB) *Store {
	return &Store{db: db}
}

func (s *Store) RunInTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if _, ok := ctx.Value(txKey{}).(pgx.Tx); ok {
		return fn(ctx)
	}
	return s.db.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return fn(context.WithValue(ctx, txKey{}, tx))
	})
}

// RunWithKeeper opens the transaction RunInTx then joins, so a write and the answer kept for its Idempotency-Key commit
// together.
func (s *Store) RunWithKeeper(ctx context.Context, fn func(ctx context.Context, keeper idempotency.Keeper) error) error {
	tenant, err := tenancy.Require(ctx)
	if err != nil {
		return err
	}
	return s.db.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return fn(context.WithValue(ctx, txKey{}, tx), idempotencypg.NewKeeper(tx, tenant.ID, idempotencypg.DefaultRetention))
	})
}

func (s *Store) runOperation(ctx context.Context, operation string, fn func(ctx context.Context, tx pgx.Tx) error) error {
	ctx, span := tracer.Start(ctx, "postgres."+operation, trace.WithSpanKind(trace.SpanKindClient))
	defer span.End()
	err := s.runWithTx(ctx, fn)
	if err != nil {
		if _, isDomain := errs.As(err); isDomain {
			span.AddEvent(err.Error())
		} else {
			span.RecordError(err)
			span.SetStatus(codes.Error, operation)
		}
	}
	return err
}

func (s *Store) runWithTx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	if tx, ok := ctx.Value(txKey{}).(pgx.Tx); ok {
		return fn(ctx, tx)
	}
	return s.db.InTx(ctx, fn, pgstore.WithReadOnly())
}

func isPgError(err error, code string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code
}

func isConstraintError(err error, code, constraint string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code && pgErr.ConstraintName == constraint
}

func nonNilMetadata(metadata map[string]string) map[string]string {
	if metadata == nil {
		return map[string]string{}
	}
	return metadata
}
