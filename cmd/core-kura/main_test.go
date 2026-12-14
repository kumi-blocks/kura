package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/kumi-labs/core-kura/internal/platform/migrate"
	"github.com/kumi-labs/core-kura/internal/platform/partition"
)

func TestRunMigrateRejectsUnknownCommands(t *testing.T) {
	for _, args := range [][]string{nil, {"down"}, {"up", "status"}} {
		if err := runMigrate(context.Background(), args, &bytes.Buffer{}); err == nil || err.Error() != migrateUsage {
			t.Errorf("%v: want usage error, got %v", args, err)
		}
	}
}

func TestRunMigrateNeedsDatabaseURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	if err := runMigrate(context.Background(), []string{"status"}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Errorf("want DATABASE_URL required, got %v", err)
	}
}

func TestWriteStatus(t *testing.T) {
	var out bytes.Buffer
	err := writeStatus(&out, []migrate.MigrationStatus{
		{Schema: "tenant_a_catalog", Version: 1, Name: "00001_catalog.sql", Applied: true, AppliedAt: time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)},
		{Schema: "tenant_a_ledger", Version: 2, Name: "00002_outbox.sql"},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{"SCHEMA", "tenant_a_catalog  1", "applied  2026-12-13T10:00:00Z", "tenant_a_ledger   2", "pending  -"} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in\n%s", want, got)
		}
	}
}

func TestRunPartitionsRejectsUnknownCommands(t *testing.T) {
	for _, args := range [][]string{nil, {"drop"}, {"ensure", "now"}} {
		if err := runPartitions(context.Background(), args, &bytes.Buffer{}); err == nil || err.Error() != partitionsUsage {
			t.Errorf("%v: want usage error, got %v", args, err)
		}
	}
}

func TestRunPartitionsNeedsDatabaseURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	if err := runPartitions(context.Background(), []string{"ensure"}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Errorf("want DATABASE_URL required, got %v", err)
	}
}

func TestWritePartitions(t *testing.T) {
	var out bytes.Buffer
	err := writePartitions(&out, []partition.Result{
		{Schema: "tenant_a_ledger", Table: "entries", HorizonMonths: 6, Created: []string{"entries_y2028m05", "entries_y2028m06"}},
		{Schema: "tenant_a_ledger", Table: "operations", HorizonMonths: 1, DefaultRows: 3, Blocked: []string{"operations_y2028m01"}},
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
