package partition

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
)

const (
	DefaultHorizonMonths = 6
	lockTimeout          = "5s"
	codeCheckViolation   = "23514"
)

// Groups are the schema groups whose range partitioned tables are kept ahead of the clock (ADR-0005).
var Groups = []string{"ledger", "read"}

type Recorder interface {
	RecordHorizon(ctx context.Context, schema, table string, months int)
	RecordDefaultRows(ctx context.Context, schema, table string, rows int64)
	RecordSuccess(ctx context.Context, at time.Time)
}

type Options struct {
	DatabaseURL string
	// Schema is the base of the product's schemas, shared by every tenant (ADR 21).
	Schema        string
	HorizonMonths int
	Now           func() time.Time
	Recorder      Recorder
}

type Result struct {
	Schema        string
	Table         string
	Created       []string
	Blocked       []string
	HorizonMonths int
	DefaultRows   int64
}

type Maintainer struct {
	logger *slog.Logger
	opts   Options
}

func New(logger *slog.Logger, opts Options) (*Maintainer, error) {
	if err := postgres.ValidateSchema(opts.Schema); err != nil {
		return nil, err
	}
	if opts.HorizonMonths < 0 {
		return nil, fmt.Errorf("partition horizon must not be negative, got %d months", opts.HorizonMonths)
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if _, err := postgres.ParseConfig(opts.DatabaseURL); err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	return &Maintainer{logger: logger, opts: opts}, nil
}

// Ensure creates the monthly partitions missing from the current month up to the horizon in the product's schemas.
// A table that fails does not stop the others; the errors come back joined.
func (m *Maintainer) Ensure(ctx context.Context) ([]Result, error) {
	config, err := postgres.ParseConfig(m.opts.DatabaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("connect database: %w", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	now := m.opts.Now()
	var results []Result
	var errs []error
	for _, group := range Groups {
		schema := m.opts.Schema + "_" + group
		parents, err := listMonthlyParents(ctx, conn, schema)
		if err != nil {
			errs = append(errs, fmt.Errorf("list partitioned tables of %s: %w", schema, err))
			continue
		}
		for _, parent := range parents {
			result, err := m.ensureTable(ctx, conn, schema, parent, now)
			if err != nil {
				errs = append(errs, fmt.Errorf("ensure partitions of %s.%s: %w", schema, parent, err))
			}
			results = append(results, result)
		}
	}
	if len(errs) == 0 && m.opts.Recorder != nil {
		m.opts.Recorder.RecordSuccess(ctx, now)
	}
	return results, errors.Join(errs...)
}

func (m *Maintainer) ensureTable(ctx context.Context, conn *pgx.Conn, schema, parent string, now time.Time) (Result, error) {
	result := Result{Schema: schema, Table: parent}
	children, err := listChildren(ctx, conn, schema, parent)
	if err != nil {
		return result, err
	}
	var createErr error
	for _, month := range listMissingMonths(children.months, now, m.opts.HorizonMonths) {
		name := buildPartitionName(parent, month)
		created, err := createPartition(ctx, conn, schema, parent, name, month)
		if isBlockedByDefault(err) {
			result.Blocked = append(result.Blocked, name)
			m.logger.WarnContext(ctx, "partition blocked by rows in the default partition",
				"db_schema", schema, "table", parent, "partition", name, "default_partition", children.defaultName)
			continue
		}
		if err != nil {
			createErr = fmt.Errorf("create partition %s: %w", name, err)
			break
		}
		children.months[month] = true
		if created {
			result.Created = append(result.Created, name)
			m.logger.InfoContext(ctx, "partition created", "db_schema", schema, "table", parent, "partition", name)
		}
	}
	if len(result.Blocked) > 0 {
		createErr = errors.Join(createErr, fmt.Errorf("rows in %s block partitions %v", children.defaultName, result.Blocked))
	}
	result.HorizonMonths = countHorizonMonths(children.months, now)
	if children.defaultName != "" {
		rows, err := countDefaultRows(ctx, conn, schema, children.defaultName)
		if err != nil {
			return result, errors.Join(createErr, fmt.Errorf("count rows in %s: %w", children.defaultName, err))
		}
		result.DefaultRows = rows
	}
	if m.opts.Recorder != nil {
		m.opts.Recorder.RecordHorizon(ctx, schema, parent, result.HorizonMonths)
		m.opts.Recorder.RecordDefaultRows(ctx, schema, parent, result.DefaultRows)
	}
	return result, createErr
}

func isBlockedByDefault(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == codeCheckViolation
}

// listMonthlyParents finds the range partitioned tables of a schema that follow the monthly naming of ADR-0005.
func listMonthlyParents(ctx context.Context, conn *pgx.Conn, schema string) ([]string, error) {
	rows, err := conn.Query(ctx, `
		SELECT DISTINCT parent.relname::text
		FROM pg_partitioned_table pt
		JOIN pg_class parent ON parent.oid = pt.partrelid
		JOIN pg_namespace ns ON ns.oid = parent.relnamespace
		JOIN pg_inherits i ON i.inhparent = parent.oid
		JOIN pg_class child ON child.oid = i.inhrelid
		WHERE ns.nspname = $1
		  AND pt.partstrat = 'r'
		  AND child.relname ~ ('^' || parent.relname || '_y[0-9]{4}m[0-9]{2}$')
		ORDER BY 1`, schema)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

type children struct {
	months      map[time.Time]bool
	defaultName string
}

func listChildren(ctx context.Context, conn *pgx.Conn, schema, parent string) (children, error) {
	rows, err := conn.Query(ctx, `
		SELECT child.relname::text, pg_get_expr(child.relpartbound, child.oid) = 'DEFAULT'
		FROM pg_inherits i
		JOIN pg_class child ON child.oid = i.inhrelid
		WHERE i.inhparent = $1::regclass`, pgx.Identifier{schema, parent}.Sanitize())
	if err != nil {
		return children{}, err
	}
	found := children{months: map[time.Time]bool{}}
	var name string
	var isDefault bool
	_, err = pgx.ForEachRow(rows, []any{&name, &isDefault}, func() error {
		if isDefault {
			found.defaultName = name
		} else if month, ok := parsePartitionMonth(parent, name); ok {
			found.months[month] = true
		}
		return nil
	})
	return found, err
}

// countDefaultRows reads the row count ANALYZE leaves in pg_class: FORCE RLS hides the rows of every tenant from a
// table owner that is not a superuser, but ANALYZE reads them all. Past its sample size the count is an estimate.
func countDefaultRows(ctx context.Context, conn *pgx.Conn, schema, table string) (int64, error) {
	quoted := pgx.Identifier{schema, table}.Sanitize()
	var rows int64
	err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout = '"+lockTimeout+"'"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "ANALYZE "+quoted); err != nil {
			return err
		}
		return tx.QueryRow(ctx, "SELECT greatest(reltuples, 0)::bigint FROM pg_class WHERE oid = $1::regclass", quoted).Scan(&rows)
	})
	return rows, err
}
