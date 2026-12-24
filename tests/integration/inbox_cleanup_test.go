//go:build integration

package integration

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/inbox"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"

	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
)

type listedTenants []tenancy.Tenant

func (l listedTenants) ListTenants() []tenancy.Tenant { return l }

// TestInboxCleanupKeepsTheEventsAReplayCanBringBack uses the projector's own ProcessOnce: an event inside the retention
// is still a duplicate after the cleanup, and the tenant the worker does not list keeps its rows.
func TestInboxCleanupKeepsTheEventsAReplayCanBringBack(t *testing.T) {
	const consumerName = "it-inbox-cleanup"
	store, _ := newProjectionStore(t)
	cleaned, other := tenancy.Tenant{ID: ids.NewV7()}, tenancy.Tenant{ID: ids.NewV7()}
	admin := connect(t, shared.adminURL)
	record := func(tenant tenancy.Tenant, age time.Duration) ids.UUID {
		t.Helper()
		id := ids.NewV7()
		_, err := admin.Exec(context.Background(), `INSERT INTO kura_read.inbox (tenant_id, consumer, event_id, processed_at) VALUES ($1, $2, $3, $4)`,
			tenant.ID, consumerName, id, time.Now().Add(-age))
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	recent, old := record(cleaned, inbox.MinRetention-time.Hour), record(cleaned, inbox.MinRetention+time.Hour)
	ofOther := record(other, inbox.MinRetention+time.Hour)
	exists := func(id ids.UUID) (found bool) {
		t.Helper()
		if err := admin.QueryRow(context.Background(), `SELECT EXISTS (SELECT 1 FROM kura_read.inbox WHERE event_id = $1)`, id).Scan(&found); err != nil {
			t.Fatal(err)
		}
		return found
	}
	pool, err := pgxpool.New(context.Background(), shared.appURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	readDB := postgres.NewDB(pool, postgres.WithSchema(productSchema, "read"))
	worker := bootstrap.NewInboxCleanupWorker(readDB, listedTenants{cleaned}, 20*time.Millisecond, 50*time.Millisecond, slog.New(slog.DiscardHandler))
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- worker.Run(ctx) }()
	for deadline := time.Now().Add(10 * time.Second); exists(old) && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}
	stop()
	if err = <-done; err != nil {
		t.Fatal(err)
	}

	if exists(old) || !exists(recent) || !exists(ofOther) {
		t.Fatalf("inbox rows left: old %t, recent %t, of the other tenant %t", exists(old), exists(recent), exists(ofOther))
	}
	duplicate, err := store.ProcessOnce(tenancy.WithTenant(context.Background(), cleaned), consumerName, recent, func(context.Context) error { return nil })
	if err != nil || !duplicate {
		t.Fatalf("an event inside the retention was applied again: duplicate = %t, err = %v", duplicate, err)
	}
}
