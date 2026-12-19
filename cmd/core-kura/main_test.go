package main

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/kumi-blocks/kura/internal/platform/migrate"
	"github.com/kumi-blocks/kura/internal/platform/partition"
)

func TestCommandsRefuseBadInvocations(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	for _, c := range []struct {
		name  string
		run   func(context.Context, []string, io.Writer) error
		usage string
		bad   [][]string
		valid []string
	}{
		{"migrate", runMigrate, migrateUsage, [][]string{nil, {"down"}, {"up", "status"}}, []string{"status"}},
		{"partitions", runPartitions, partitionsUsage, [][]string{nil, {"drop"}, {"ensure", "now"}}, []string{"ensure"}},
	} {
		for _, args := range c.bad {
			if err := c.run(context.Background(), args, &bytes.Buffer{}); err == nil || err.Error() != c.usage {
				t.Errorf("%s %v: want usage error, got %v", c.name, args, err)
			}
		}
		if err := c.run(context.Background(), c.valid, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
			t.Errorf("%s %v: want DATABASE_URL required, got %v", c.name, c.valid, err)
		}
	}
}

func TestWriteStatus(t *testing.T) {
	var out bytes.Buffer
	err := writeStatus(&out, []migrate.MigrationStatus{
		{Schema: "kura_catalog", Version: 1, Name: "00001_catalog.sql", Applied: true, AppliedAt: time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)},
		{Schema: "kura_ledger", Version: 2, Name: "00002_outbox.sql"},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{"SCHEMA", "kura_catalog  1", "applied  2026-12-13T10:00:00Z", "kura_ledger   2", "pending  -"} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in\n%s", want, got)
		}
	}
}

func TestWritePartitions(t *testing.T) {
	var out bytes.Buffer
	err := writePartitions(&out, []partition.Result{
		{Schema: "kura_ledger", Table: "entries", HorizonMonths: 6, Created: []string{"entries_y2028m05", "entries_y2028m06"}},
		{Schema: "kura_ledger", Table: "operations", HorizonMonths: 1, DefaultRows: 3, Blocked: []string{"operations_y2028m01"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{"HORIZON MONTHS  DEFAULT ROWS", "entries     6               0             entries_y2028m05,entries_y2028m06  -", "operations  1               3             -                                  operations_y2028m01"} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in\n%s", want, got)
		}
	}
}
