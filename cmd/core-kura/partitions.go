package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/kumi-blocks/libs/kumi-runtime/go/config"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"

	"github.com/kumi-blocks/kura/internal/platform/partition"
)

const partitionsUsage = "usage: core-kura partitions ensure"

type partitionsConfig struct {
	DatabaseURL   string `env:"DATABASE_URL,notEmpty"`
	HorizonMonths int    `env:"KURA_PARTITION_HORIZON_MONTHS" envDefault:"6"`
	Tenancy       tenancy.Config
}

func runPartitions(ctx context.Context, args []string, out io.Writer) error {
	if len(args) != 1 || args[0] != "ensure" {
		return errors.New(partitionsUsage)
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	cfg, err := config.Load[partitionsConfig]()
	if err != nil {
		return fmt.Errorf("parse partitions config: %w", err)
	}
	resolver, err := tenancy.NewStaticResolver(cfg.Tenancy)
	if err != nil {
		return err
	}
	maintainer, err := partition.New(slog.New(slog.NewJSONHandler(os.Stderr, nil)), partition.Options{
		DatabaseURL:   cfg.DatabaseURL,
		Tenants:       resolver.ListTenants(),
		HorizonMonths: cfg.HorizonMonths,
	})
	if err != nil {
		return err
	}
	results, err := maintainer.Ensure(ctx)
	return errors.Join(writePartitions(out, results), err)
}

func writePartitions(out io.Writer, results []partition.Result) error {
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "SCHEMA\tTABLE\tHORIZON MONTHS\tDEFAULT ROWS\tCREATED\tBLOCKED")
	for _, r := range results {
		fmt.Fprintf(w, "%s\t%s\t%d\t%d\t%s\t%s\n", r.Schema, r.Table, r.HorizonMonths, r.DefaultRows, joinNames(r.Created), joinNames(r.Blocked))
	}
	return w.Flush()
}

func joinNames(names []string) string {
	if len(names) == 0 {
		return "-"
	}
	return strings.Join(names, ",")
}
