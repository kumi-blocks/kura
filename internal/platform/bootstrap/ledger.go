package bootstrap

import (
	"log/slog"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	pgstore "github.com/kumi-blocks/libs/kumi-store/go/postgres"

	catalogpg "github.com/kumi-blocks/kura/internal/catalog/adapters/postgres"
	feespg "github.com/kumi-blocks/kura/internal/fees/adapters/postgres"
	idempotencypg "github.com/kumi-blocks/kura/internal/idempotency/postgres"
	ledgerpg "github.com/kumi-blocks/kura/internal/ledger/adapters/postgres"
	"github.com/kumi-blocks/kura/internal/ledger/command"
	"github.com/kumi-blocks/kura/internal/ledger/httpapi"
)

func NewPostingStore(db *pgstore.DB, txOptions ...pgstore.TxOption) *ledgerpg.Store {
	rules := catalogpg.NewPostingRules()
	return ledgerpg.NewStore(db, rules, feespg.NewSchedule(rules), idempotencypg.DefaultRetention, txOptions...)
}

func NewTransactionRoutes(db *pgstore.DB, logger *slog.Logger) *httpapi.TransactionRoutes {
	store := NewPostingStore(db)
	c := clock.System()
	return httpapi.NewTransactionRoutes(logger, command.NewCreateTransaction(store, c), command.NewSimulateFees(store, c))
}

func NewHoldRoutes(db *pgstore.DB, logger *slog.Logger) *httpapi.HoldRoutes {
	store := NewPostingStore(db)
	c := clock.System()
	return httpapi.NewHoldRoutes(logger, command.NewCreateHold(store, c), command.NewCommitHold(store, c), command.NewCancelHold(store, c))
}

func NewReversalRoutes(db *pgstore.DB, logger *slog.Logger) *httpapi.ReversalRoutes {
	return httpapi.NewReversalRoutes(logger, command.NewReverseTransaction(NewPostingStore(db), clock.System()))
}

func NewScheduledTransactionRoutes(db *pgstore.DB, logger *slog.Logger) *httpapi.ScheduledTransactionRoutes {
	store := NewPostingStore(db)
	c := clock.System()
	return httpapi.NewScheduledTransactionRoutes(logger, command.NewCreateScheduledTransaction(store, c), command.NewCancelScheduledTransaction(store, c))
}
