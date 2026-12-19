package bootstrap

import (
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
