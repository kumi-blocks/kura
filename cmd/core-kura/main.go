package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"text/tabwriter"

	"github.com/caarlos0/env/v11"
	"github.com/kumi-labs/kumi-tenancy/go/tenancy"

	"github.com/kumi-labs/core-kura/internal/platform/bootstrap"
	"github.com/kumi-labs/core-kura/internal/platform/migrate"
	"github.com/kumi-labs/core-kura/migrations"
)

const migrateUsage = "usage: core-kura migrate <up|status>"

var version = "dev"

type migrateConfig struct {
	DatabaseURL string `env:"DATABASE_URL,notEmpty"`
	AppRole     string `env:"DATABASE_APP_ROLE"`
	Tenancy     tenancy.Config
}

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "healthcheck":
			return bootstrap.CheckHealth(ctx)
		case "migrate":
			return runMigrate(ctx, args[1:], os.Stdout)
		case "partitions":
			return runPartitions(ctx, args[1:], os.Stdout)
		case "reproject":
			return runReproject(ctx, args[1:])
		}
	}
	return bootstrap.Run(ctx, version)
}

func runReproject(ctx context.Context, args []string) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	return bootstrap.Reproject(ctx, args, os.Stdout)
}

func runMigrate(ctx context.Context, args []string, out io.Writer) error {
	if len(args) != 1 || (args[0] != "up" && args[0] != "status") {
		return errors.New(migrateUsage)
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	cfg, err := env.ParseAs[migrateConfig]()
	if err != nil {
		return fmt.Errorf("parse migrate config: %w", err)
	}
	bases, err := migrate.ListBaseSchemas(cfg.Tenancy)
	if err != nil {
		return err
	}
	migrator, err := migrate.New(slog.New(slog.NewJSONHandler(out, nil)), migrate.Options{
		DatabaseURL: cfg.DatabaseURL,
		AppRole:     cfg.AppRole,
		Source:      migrations.FS,
		BaseSchemas: bases,
	})
	if err != nil {
		return err
	}
	if args[0] == "up" {
		return migrator.Up(ctx)
	}
	statuses, err := migrator.Status(ctx)
	if err != nil {
		return err
	}
	return writeStatus(out, statuses)
}

func writeStatus(out io.Writer, statuses []migrate.MigrationStatus) error {
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "SCHEMA\tVERSION\tMIGRATION\tSTATE\tAPPLIED AT")
	for _, s := range statuses {
		state, appliedAt := "pending", "-"
		if s.Applied {
			state, appliedAt = "applied", s.AppliedAt.UTC().Format("2006-01-02T15:04:05Z")
		}
		fmt.Fprintf(w, "%s\t%d\t%s\t%s\t%s\n", s.Schema, s.Version, s.Name, state, appliedAt)
	}
	return w.Flush()
}
