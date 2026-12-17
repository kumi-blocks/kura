package bootstrap

import (
	"log/slog"
	"testing"
	"time"
)

func TestValidateSchedulerConfig(t *testing.T) {
	for name, cfg := range map[string]Config{
		"no interval": {SchedulerBatch: 10},
		"no batch":    {SchedulerInterval: time.Second},
	} {
		if err := validateSchedulerConfig(cfg); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if err := validateSchedulerConfig(Config{SchedulerInterval: time.Second, SchedulerBatch: 10}); err != nil {
		t.Errorf("want valid config accepted, got %v", err)
	}
}

func TestSchedulerWorkerUsesTheJobsDatabaseOnly(t *testing.T) {
	sel := selection{worker: true, workers: Workers{Scheduler: true}}
	if !sel.usesJobsDB() || sel.usesWriteDB() || sel.usesReadDB() {
		t.Fatalf("scheduler worker: jobs %v write %v read %v, want jobs only", sel.usesJobsDB(), sel.usesWriteDB(), sel.usesReadDB())
	}
}

func TestSchedulerWorkerIsNamedAfterItsLoops(t *testing.T) {
	worker, err := NewSchedulerWorker(nil, &changingTenants{}, SchedulerOptions{
		Scan: time.Second, Interval: time.Second, Batch: 10, Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := worker.Name(); got != "scheduled-postings" {
		t.Fatalf("worker name %q, want scheduled-postings", got)
	}
}
