package bootstrap

import (
	"testing"
	"time"
)

func TestValidateClosingConfig(t *testing.T) {
	valid := Config{ClosingInterval: time.Minute, ClosingDelay: 5 * time.Minute, ClosingTimeout: 5 * time.Minute}
	if err := validateClosingConfig(valid); err != nil {
		t.Errorf("want valid config accepted, got %v", err)
	}
	noDelay := valid
	noDelay.ClosingDelay = 0
	if err := validateClosingConfig(noDelay); err != nil {
		t.Errorf("want a zero delay accepted, got %v", err)
	}
	for name, change := range map[string]func(*Config){
		"no interval":    func(c *Config) { c.ClosingInterval = 0 },
		"negative delay": func(c *Config) { c.ClosingDelay = -time.Second },
		"no timeout":     func(c *Config) { c.ClosingTimeout = 0 },
	} {
		cfg := valid
		change(&cfg)
		if err := validateClosingConfig(cfg); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestClosingWorkerUsesTheWriteDatabase(t *testing.T) {
	sel := selection{worker: true, workers: Workers{Closing: true}}
	if !sel.usesWriteDB() || sel.usesReadDB() {
		t.Fatalf("closing worker: write %v read %v, want write only", sel.usesWriteDB(), sel.usesReadDB())
	}
}
