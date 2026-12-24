package bootstrap

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/consumer"
	"github.com/kumi-blocks/libs/kumi-events/go/inbox"
	"github.com/kumi-blocks/libs/kumi-runtime/go/config"
	pgstore "github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"

	"github.com/kumi-blocks/kura/internal/platform/migrate"
	projectionkafka "github.com/kumi-blocks/kura/internal/projection/adapters/kafka"
	projectionpg "github.com/kumi-blocks/kura/internal/projection/adapters/postgres"
	"github.com/kumi-blocks/kura/internal/projection/httpapi"
	"github.com/kumi-blocks/kura/internal/projection/projector"
	"github.com/kumi-blocks/kura/internal/projection/query"
)

const readSchemaSuffix = "read"

func NewQueryRoutes(readDB *pgstore.DB, logger *slog.Logger) *httpapi.QueryRoutes {
	store := projectionpg.NewStore(readDB)
	return httpapi.NewQueryRoutes(httpapi.QueryUseCases{
		GetTransaction:            query.NewGetTransaction(store),
		ListTransactions:          query.NewListTransactions(store),
		GetHold:                   query.NewGetHold(store),
		ListHolds:                 query.NewListHolds(store),
		GetBalance:                query.NewGetBalance(store),
		ListBalances:              query.NewListBalances(store),
		GetStatement:              query.NewGetStatement(store),
		GetScheduledTransaction:   query.NewGetScheduledTransaction(store),
		ListScheduledTransactions: query.NewListScheduledTransactions(store),
		GetDailyClose:             query.NewGetDailyClose(store),
		ListDailyCloses:           query.NewListDailyCloses(store),
		ListDailyCloseBalances:    query.NewListDailyCloseBalances(store),
	}, httpapi.CatalogUseCases{
		GetLedger:          query.NewGetLedger(store),
		ListLedgers:        query.NewListLedgers(store),
		GetAsset:           query.NewGetAsset(store),
		ListAssets:         query.NewListAssets(store),
		GetAccount:         query.NewGetAccount(store),
		ListAccounts:       query.NewListAccounts(store),
		ListHolderAccounts: query.NewListHolderAccounts(store),
		GetRoute:           query.NewGetRoute(store),
		ListRoutes:         query.NewListRoutes(store),
		GetFeePackage:      query.NewGetFeePackage(store),
		GetHolder:          query.NewGetHolder(store),
		ListHolders:        query.NewListHolders(store),
	}, clock.System(), logger)
}

func NewProjectorConsumer(readDB *pgstore.DB, brokers []string, groupSuffix string, resolver tenancy.Resolver, logger *slog.Logger) (*consumer.Consumer, error) {
	store := projectionpg.NewStore(readDB)
	p, err := projector.New(store, clock.System(), logger)
	if err != nil {
		return nil, err
	}
	return consumer.New(consumer.Config{
		Name:    projector.ConsumerName + groupSuffix,
		Brokers: brokers,
		Topics:  projector.Topics,
		Tenants: resolver,
		Logger:  logger,
	}, consumer.NewPatientDeduper(store, inbox.IsPassing, logger), p.HandleEvent)
}

const reprojectUsage = "usage: core-kura reproject --tenant <tenant id>"

// Reproject rebuilds the read model of one tenant from the Kura topics (ADR-0004, item 6).
func Reproject(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("reproject", flag.ContinueOnError)
	flags.SetOutput(out)
	tenantFlag := flags.String("tenant", "", "id of the tenant whose read model is rebuilt")
	if err := flags.Parse(args); err != nil || *tenantFlag == "" || flags.NArg() != 0 {
		return errors.New(reprojectUsage)
	}
	tenantID, err := ids.Parse(*tenantFlag)
	if err != nil {
		return fmt.Errorf("--tenant must be a tenant id: %w", err)
	}
	cfg, err := config.Load[Config]()
	if err != nil {
		return err
	}
	if len(cfg.KafkaBrokers) == 0 {
		return errors.New("KAFKA_BROKERS is required to reproject")
	}
	if err = migrate.ValidateSchema(cfg.Schema); err != nil {
		return err
	}
	tenant := tenancy.Tenant{ID: tenantID}
	readCfg := cfg.Database
	if cfg.ReadDatabaseURL != "" {
		readCfg.URL = cfg.ReadDatabaseURL
	}
	pool, err := pgstore.NewPool(ctx, readCfg)
	if err != nil {
		return err
	}
	defer pool.Close()
	logger := slog.New(slog.NewJSONHandler(out, nil))
	store := projectionpg.NewStore(pgstore.NewDB(pool, pgstore.WithSchema(cfg.Schema, readSchemaSuffix)))
	p, err := projector.New(store, clock.System(), logger)
	if err != nil {
		return err
	}
	result, err := projector.NewReproject(store, store, p, projectionkafka.NewEventLog(cfg.KafkaBrokers), logger).Execute(ctx, tenant)
	if err != nil {
		return err
	}
	logger.InfoContext(ctx, "read model rebuilt", "tenant_id", tenant.ID.String(), "applied", result.Applied, "skipped", result.Skipped)
	return nil
}
