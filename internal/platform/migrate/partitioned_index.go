package migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

const (
	maxIdentifierLen      = 63
	maxAttachRounds       = 5
	indexLockTimeout      = "5s"
	indexStatementTimeout = "30min"
)

// PartitionedIndex is an index on a range-partitioned table, built without blocking writes: Postgres refuses
// CREATE INDEX CONCURRENTLY on the parent, so Build creates the parent index ON ONLY, builds each partition's
// index CONCURRENTLY and attaches it. The parent index turns valid once every partition has one attached.
type PartitionedIndex struct {
	Table   string
	Name    string
	Unique  bool
	Method  string
	Columns []string
	// With is the storage parameters of the index, such as "pages_per_range = 32" for a BRIN.
	With string
}

// Build creates the index on the parent and on every partition. It must run outside a transaction, as a goose
// Go migration with RunDB, and can run again after a failure: it drops what a failed concurrent build left
// invalid and attaches what is missing.
func (idx PartitionedIndex) Build(ctx context.Context, db *sql.DB) error {
	if err := idx.validate(); err != nil {
		return err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("open connection: %w", err)
	}
	defer func() { _ = conn.Close() }()
	for _, statement := range []string{
		"SET lock_timeout = '" + indexLockTimeout + "'",
		"SET statement_timeout = '" + indexStatementTimeout + "'",
	} {
		if _, err := conn.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("prepare session: %w", err)
		}
	}
	defer func() {
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), "RESET lock_timeout")
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), "RESET statement_timeout")
	}()
	if _, err := conn.ExecContext(ctx, idx.buildCreateStatement(false, idx.Name, idx.Table)); err != nil {
		return fmt.Errorf("create index %s on only %s: %w", idx.Name, idx.Table, err)
	}
	for range maxAttachRounds {
		partitions, err := idx.listUnindexedPartitions(ctx, conn)
		if err != nil {
			return err
		}
		if len(partitions) == 0 {
			return idx.checkValid(ctx, conn)
		}
		for _, partition := range partitions {
			if err := idx.buildPartition(ctx, conn, partition); err != nil {
				return err
			}
		}
	}
	return fmt.Errorf("index %s still misses partitions after %d rounds", idx.Name, maxAttachRounds)
}

func (idx PartitionedIndex) validate() error {
	if idx.Table == "" || len(idx.Columns) == 0 {
		return errors.New("partitioned index needs a table and columns")
	}
	if !strings.HasPrefix(idx.Name, idx.Table+"_") {
		return fmt.Errorf("index %s must start with %s_ so each partition's index can be named after it", idx.Name, idx.Table)
	}
	if len(idx.Name) > maxIdentifierLen {
		return fmt.Errorf("index name %s is longer than %d characters", idx.Name, maxIdentifierLen)
	}
	return nil
}

func (idx PartitionedIndex) buildPartitionIndexName(partition string) string {
	return partition + strings.TrimPrefix(idx.Name, idx.Table)
}

func (idx PartitionedIndex) buildCreateStatement(concurrently bool, name, table string) string {
	var b strings.Builder
	b.WriteString("CREATE ")
	if idx.Unique {
		b.WriteString("UNIQUE ")
	}
	b.WriteString("INDEX ")
	if concurrently {
		b.WriteString("CONCURRENTLY ")
	}
	b.WriteString("IF NOT EXISTS ")
	b.WriteString(pgx.Identifier{name}.Sanitize())
	b.WriteString(" ON ")
	if !concurrently {
		b.WriteString("ONLY ")
	}
	b.WriteString(pgx.Identifier{table}.Sanitize())
	if idx.Method != "" {
		b.WriteString(" USING " + pgx.Identifier{idx.Method}.Sanitize())
	}
	columns := make([]string, 0, len(idx.Columns))
	for _, column := range idx.Columns {
		columns = append(columns, pgx.Identifier{column}.Sanitize())
	}
	b.WriteString(" (" + strings.Join(columns, ", ") + ")")
	if idx.With != "" {
		b.WriteString(" WITH (" + idx.With + ")")
	}
	return b.String()
}

func (idx PartitionedIndex) listUnindexedPartitions(ctx context.Context, conn *sql.Conn) ([]string, error) {
	rows, err := conn.QueryContext(ctx, `
		SELECT c.relname
		FROM pg_inherits i
		JOIN pg_class c ON c.oid = i.inhrelid
		WHERE i.inhparent = to_regclass(quote_ident(current_schema()) || '.' || quote_ident($1))
		  AND NOT EXISTS (
		      SELECT 1
		      FROM pg_inherits ii
		      JOIN pg_index x ON x.indexrelid = ii.inhrelid
		      WHERE ii.inhparent = to_regclass(quote_ident(current_schema()) || '.' || quote_ident($2))
		        AND x.indrelid = c.oid)
		ORDER BY c.relname`, idx.Table, idx.Name)
	if err != nil {
		return nil, fmt.Errorf("list partitions of %s without %s: %w", idx.Table, idx.Name, err)
	}
	defer func() { _ = rows.Close() }()
	var partitions []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("list partitions of %s without %s: %w", idx.Table, idx.Name, err)
		}
		partitions = append(partitions, name)
	}
	return partitions, rows.Err()
}

func (idx PartitionedIndex) buildPartition(ctx context.Context, conn *sql.Conn, partition string) error {
	name := idx.buildPartitionIndexName(partition)
	if len(name) > maxIdentifierLen {
		return fmt.Errorf("index name %s for partition %s is longer than %d characters", name, partition, maxIdentifierLen)
	}
	quoted := pgx.Identifier{name}.Sanitize()
	var valid sql.NullBool
	err := conn.QueryRowContext(ctx, `
		SELECT x.indisvalid
		FROM pg_index x
		WHERE x.indexrelid = to_regclass(quote_ident(current_schema()) || '.' || quote_ident($1))`, name).Scan(&valid)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read index %s: %w", name, err)
	}
	if valid.Valid && !valid.Bool {
		if _, err := conn.ExecContext(ctx, "DROP INDEX CONCURRENTLY IF EXISTS "+quoted); err != nil {
			return fmt.Errorf("drop invalid index %s: %w", name, err)
		}
	}
	if _, err := conn.ExecContext(ctx, idx.buildCreateStatement(true, name, partition)); err != nil {
		return fmt.Errorf("create index %s on %s: %w", name, partition, err)
	}
	if _, err := conn.ExecContext(ctx, "ALTER INDEX "+pgx.Identifier{idx.Name}.Sanitize()+" ATTACH PARTITION "+quoted); err != nil {
		return fmt.Errorf("attach index %s to %s: %w", name, idx.Name, err)
	}
	return nil
}

func (idx PartitionedIndex) checkValid(ctx context.Context, conn *sql.Conn) error {
	var valid bool
	err := conn.QueryRowContext(ctx, `
		SELECT x.indisvalid
		FROM pg_index x
		WHERE x.indexrelid = to_regclass(quote_ident(current_schema()) || '.' || quote_ident($1))`, idx.Name).Scan(&valid)
	if err != nil {
		return fmt.Errorf("read index %s: %w", idx.Name, err)
	}
	if !valid {
		return fmt.Errorf("index %s has every partition attached but is still invalid", idx.Name)
	}
	return nil
}
