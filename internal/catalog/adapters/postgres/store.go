package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/kumi-labs/kumi-core/go/errs"
	"github.com/kumi-labs/kumi-core/go/page"
	pgstore "github.com/kumi-labs/kumi-store/go/postgres"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/kumi-labs/core-kura/internal/catalog/domain"
)

const (
	instrumentationName = "github.com/kumi-labs/core-kura/internal/catalog/adapters/postgres"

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

func readAfterID(req page.Request) any {
	if req.After == nil {
		return nil
	}
	return req.After.ID
}
