//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/provisioning"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/kumi-blocks/libs/kumi-testkit/go"
	"github.com/kumi-blocks/libs/kumi-testkit/go/authtest"
	tenantsrest "github.com/kumi-blocks/libs/kumi-hashira-client/go/tenants/v1/rest"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

const ledgerTopic = "kura.ledger.v1"

func TestTenantProvisionedAtRuntimeIsServedAndRelayed(t *testing.T) {
	ctx := context.Background()
	if err := broker.CreateTopics(ctx, topicPartitions, provisioning.DefaultRequestTopic, provisioning.DefaultReplyTopic, "hashira.tenant.v1"); err != nil && !strings.Contains(err.Error(), "TOPIC_ALREADY_EXISTS") {
		t.Fatal(err)
	}
	producer, err := kgo.NewClient(kgo.SeedBrokers(broker.Seeds...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(producer.Close)
	f := startFakeHashira(t)
	baseURL := startKuraOnHashira(t, f, map[string]string{
		"RUN_MODE":                      "all",
		"KURA_WORKERS":                  "relay,provisioner",
		"KURA_PROVISIONER_DATABASE_URL": shared.adminURL,
		"DATABASE_APP_ROLE":             appUser,
		"KURA_TENANT_SCAN_INTERVAL":     "200ms",
	})
	tenant := tenancy.Tenant{ID: ids.NewV7(), Resources: tenancy.Resources{Schema: "tenant_runtime"}}
	created := buildHashiraTenant(tenant, 1, tenantsrest.Active)
	f.put(created)

	request := buildProvisioningRequest(tenant, 1)
	produceProvisioningRequest(t, producer, request)
	reply := waitForReply(t, request.RunId)
	if reply.Status != "completed" || len(reply.Steps) != 4 {
		t.Fatalf("reply = %+v", reply)
	}
	produceProvisioningRequest(t, producer, buildProvisioningRequest(tenant, 2))
	if again := waitForReply(t, request.RunId, 2); again.Status != "completed" {
		t.Fatalf("a repeated request must complete again: %+v", again)
	}

	intruder := tenancy.Tenant{ID: ids.NewV7(), Resources: tenant.Resources}
	conflicting := buildProvisioningRequest(intruder, 1)
	conflicting.RunId = tenantsrest.Id(ids.NewV7())
	produceProvisioningRequest(t, producer, conflicting)
	if refused := waitForReply(t, conflicting.RunId); refused.Status != "failed" || refused.FailedStep == nil || *refused.FailedStep != provisioning.StepSchema {
		t.Fatalf("a schema owned by another tenant must be refused: %+v", refused)
	}

	ledgerID := createLedger(t, baseURL, tenant.ID)
	testkit.WaitFor(t, "the new tenant's ledger event to be relayed", func() bool {
		return hasTenantRecord(t, ledgerTopic, tenant.ID, ledgerID)
	})
}

func buildProvisioningRequest(tenant tenancy.Tenant, attempt int32) tenantsrest.ProvisioningRequest {
	return tenantsrest.ProvisioningRequest{
		RunId: tenantsrest.Id(runID), TenantId: tenantsrest.Id(tenant.ID), Block: "kura", Action: provisioning.ActionProvision,
		Mode: tenantsrest.Shared, Placement: tenantsrest.BlockPlacement{Schema: tenant.Resources.Schema, TopicPrefix: "kura."}, TenantVersion: 1, Attempt: attempt,
	}
}

var runID = ids.NewV7()

func produceProvisioningRequest(t *testing.T, producer *kgo.Client, req tenantsrest.ProvisioningRequest) {
	t.Helper()
	payload, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	platformTenantID, err := ids.Parse(platformTenant)
	if err != nil {
		t.Fatal(err)
	}
	record, err := cloudevent.BuildRecord("kumi/platform-hashira", outbox.Message{
		ID: ids.NewV7(), TenantID: platformTenantID, AggregateType: "provisioning", AggregateID: ids.UUID(req.TenantId).String(),
		EventType: provisioning.RequestedType, Topic: provisioning.DefaultRequestTopic, Payload: payload, CreatedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := producer.ProduceSync(context.Background(), record).FirstErr(); err != nil {
		t.Fatal(err)
	}
}

func waitForReply(t *testing.T, run tenantsrest.Id, attempt ...int32) tenantsrest.ProvisioningReply {
	t.Helper()
	want := int32(1)
	if len(attempt) > 0 {
		want = attempt[0]
	}
	var found tenantsrest.ProvisioningReply
	testkit.WaitFor(t, "the provisioning reply", func() bool {
		for _, record := range readAllRecords(t, provisioning.DefaultReplyTopic) {
			var reply tenantsrest.ProvisioningReply
			if json.Unmarshal(record.Value, &reply) == nil && reply.RunId == run && reply.Attempt == want {
				found = reply
				return true
			}
		}
		return false
	})
	return found
}

func createLedger(t *testing.T, baseURL string, tenantID ids.UUID) string {
	t.Helper()
	body := []byte(`{"name":"runtime-tenant"}`)
	req, err := http.NewRequest(http.MethodPost, baseURL+"/ledger/v1/ledgers", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", ids.NewV7().String())
	authtest.SetToken(req, tenantID, string(httpkit.ScopeLedgersWrite))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var ledger struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&ledger); err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("create ledger: status = %d err = %v", resp.StatusCode, err)
	}
	return ledger.ID
}

func hasTenantRecord(t *testing.T, topic string, tenantID ids.UUID, aggregateID string) bool {
	t.Helper()
	for _, record := range readAllRecords(t, topic) {
		event, err := cloudevent.ParseRecord(record)
		if err == nil && event.TenantID == tenantID && event.Subject == aggregateID {
			return true
		}
	}
	return false
}

func readAllRecords(t *testing.T, topic string) []*kgo.Record {
	t.Helper()
	client, err := kgo.NewClient(kgo.SeedBrokers(broker.Seeds...), kgo.ConsumeTopics(topic), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var records []*kgo.Record
	for {
		fetches := client.PollFetches(ctx)
		if ctx.Err() != nil {
			return records
		}
		records = append(records, fetches.Records()...)
	}
}
