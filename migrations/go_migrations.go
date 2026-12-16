package migrations

import (
	"context"
	"database/sql"

	"github.com/pressly/goose/v3"

	"github.com/kumi-labs/core-kura/internal/platform/migrate"
)

// brinStorage keeps a BRIN on created_at selective: autosummarize asks autovacuum to summarize each range once it
// fills, since a range without summary matches every query, and 32 pages per range narrow a day to few blocks.
const brinStorage = "pages_per_range = 32, autosummarize = on"

// Go holds the migrations written in Go, per group. Their versions share the sequence of the group's SQL files.
var Go = map[string][]*goose.Migration{
	"ledger": {
		goose.NewGoMigration(10, &goose.GoFunc{RunDB: buildIndexes(
			migrate.PartitionedIndex{
				Table: "entries", Name: "entries_tenant_transaction_seq_idx", Unique: true,
				Columns: []string{"tenant_id", "transaction_id", "seq", "created_at"},
			},
			migrate.PartitionedIndex{
				Table: "operations", Name: "operations_tenant_balance_version_idx", Unique: true,
				Columns: []string{"tenant_id", "account_id", "asset_code", "balance_key", "balance_version", "created_at"},
			},
			migrate.PartitionedIndex{Table: "transactions", Name: "transactions_created_at_brin_idx", Method: "brin", Columns: []string{"created_at"}, With: brinStorage},
			migrate.PartitionedIndex{Table: "entries", Name: "entries_created_at_brin_idx", Method: "brin", Columns: []string{"created_at"}, With: brinStorage},
			migrate.PartitionedIndex{Table: "operations", Name: "operations_created_at_brin_idx", Method: "brin", Columns: []string{"created_at"}, With: brinStorage},
		)}, nil),
	},
}

func buildIndexes(indexes ...migrate.PartitionedIndex) func(context.Context, *sql.DB) error {
	return func(ctx context.Context, db *sql.DB) error {
		for _, idx := range indexes {
			if err := idx.Build(ctx, db); err != nil {
				return err
			}
		}
		return nil
	}
}
