package bootstrap

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-runtime/go/app"
)

func TestValidatePartitionsConfig(t *testing.T) {
	for name, cfg := range map[string]Config{
		"no database url": {PartitionInterval: time.Hour},
		"no interval":     {PartitionsDatabaseURL: "postgres://localhost/db"},
	} {
		if err := validatePartitionsConfig(cfg); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if err := validatePartitionsConfig(Config{PartitionsDatabaseURL: "postgres://localhost/db", PartitionInterval: time.Hour}); err != nil {
		t.Errorf("want valid config accepted, got %v", err)
	}
}

func TestImmediateLoopRunsBeforeTheFirstTick(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	fn := func(context.Context) error {
		calls++
		cancel()
		return errors.New("database down")
	}
	loop := &immediateLoop{Component: app.NewPollingLoop("partitions", time.Hour, logger, fn), fn: fn, logger: logger}
	if err := loop.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Errorf("calls = %d, want 1", calls)
	}
}
