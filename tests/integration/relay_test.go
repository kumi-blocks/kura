//go:build integration

package integration

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/kumi-blocks/libs/kumi-testkit/go/kafkatest"
)

const relayTopic = "kumi.kura.relay-test"

func startWorker(t *testing.T) {
	t.Helper()
	for key, value := range map[string]string{
		"RUN_MODE":             "worker",
		"DATABASE_URL":         shared.appURL,
		"DATABASE_SCHEMA":      productSchema,
		"TENANCY_FEED":         "file",
		"TENANCY_FEED_FILE":    writeTenantsFile(t),
		"KAFKA_BROKERS":        strings.Join(broker.Seeds, ","),
		"ADMIN_ADDR":           "127.0.0.1:0",
		"OTEL_SDK_DISABLED":    "true",
		"SHUTDOWN_DRAIN_DELAY": "0s",
	} {
		t.Setenv(key, value)
	}
	verifier := setLicenseEnv(t, time.Now().Add(24*time.Hour))
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan error, 1)
	go func() { stopped <- bootstrap.Run(ctx, "test", bootstrap.WithLicenseVerifier(verifier)) }()
	t.Cleanup(func() {
		cancel()
		if err := <-stopped; err != nil {
			t.Errorf("worker stopped with error: %v", err)
		}
	})
}

func writeEvent(t *testing.T, db *postgres.DB, tenant tenancy.Tenant) string {
	t.Helper()
	aggregateID := ids.NewV7().String()
	err := db.InTx(tenancy.WithTenant(context.Background(), tenant), func(ctx context.Context, tx pgx.Tx) error {
		return outbox.Write(ctx, tx, outbox.Message{
			AggregateType:    "account",
			AggregateID:      aggregateID,
			AggregateVersion: 1,
			EventType:        "kura.account.created.v1",
			Topic:            relayTopic,
			Payload:          []byte(`{}`),
		})
	})
	if err != nil {
		t.Fatalf("write outbox of %s: %v", tenant.ID, err)
	}
	return aggregateID
}

func TestWorkerRelaysTheOutboxOfEveryTenant(t *testing.T) {
	pool, err := postgres.NewPool(context.Background(), postgres.Config{URL: shared.appURL})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	db := postgres.NewDB(pool, postgres.WithSchema(productSchema, "ledger", "catalog"))

	want := map[string]kafkatest.CloudEvent{}
	for _, tenant := range sharedTenants.Tenants {
		event := kafkatest.CloudEvent{Type: "kura.account.created.v1", TenantID: tenant.ID.String(), AggregateID: writeEvent(t, db, tenant)}
		want[event.TenantID+":"+event.AggregateID] = event
	}
	startWorker(t)

	for _, record := range broker.ReadRecords(t, relayTopic, len(want)) {
		event, ok := want[string(record.Key)]
		if !ok {
			t.Errorf("unexpected record %s", record.Key)
			continue
		}
		kafkatest.AssertCloudEvent(t, record, event)
		delete(want, string(record.Key))
	}
	if len(want) != 0 {
		t.Errorf("records not relayed: %v", want)
	}
}
