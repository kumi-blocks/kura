package bootstrap

import (
	"context"
	"errors"
	"log/slog"

	"github.com/kumi-blocks/libs/kumi-runtime/go/app"

	"github.com/kumi-blocks/kura/internal/platform/partition"
)

const partitionsComponent = "partition-maintainer"

func addPartitionMaintainer(a *app.App, cfg Config) error {
	if err := validatePartitionsConfig(cfg); err != nil {
		return err
	}
	recorder, err := partition.NewMetricRecorder(nil)
	if err != nil {
		return err
	}
	tenants, err := buildRegistry(cfg, cfg.PartitionsDatabaseURL)
	if err != nil {
		return err
	}
	ensure := func(ctx context.Context) error {
		listed, err := tenants.ListTenants(ctx)
		if err != nil || len(listed) == 0 {
			return err
		}
		maintainer, err := partition.New(a.Logger(), partition.Options{
			DatabaseURL:   cfg.PartitionsDatabaseURL,
			Tenants:       listed,
			HorizonMonths: cfg.PartitionHorizonMonths,
			Recorder:      recorder,
		})
		if err != nil {
			return err
		}
		_, err = maintainer.Ensure(ctx)
		return err
	}
	a.AddWorker(&immediateLoop{
		Component: app.NewPollingLoop(partitionsComponent, cfg.PartitionInterval, a.Logger(), ensure),
		fn:        ensure,
		logger:    a.Logger().With("component", partitionsComponent),
	})
	return nil
}

func validatePartitionsConfig(cfg Config) error {
	if cfg.PartitionsDatabaseURL == "" {
		return errors.New("KURA_PARTITIONS_DATABASE_URL is required to run the partitions worker")
	}
	if cfg.PartitionInterval <= 0 {
		return errors.New("KURA_PARTITION_INTERVAL must be positive")
	}
	return nil
}

// immediateLoop runs fn once at start, so a daily loop does not wait a day after a deploy.
type immediateLoop struct {
	app.Component
	fn     func(context.Context) error
	logger *slog.Logger
}

func (l *immediateLoop) Run(ctx context.Context) error {
	if err := l.fn(ctx); err != nil {
		l.logger.ErrorContext(ctx, "poll iteration failed", "error", err)
	}
	return l.Component.Run(ctx)
}
