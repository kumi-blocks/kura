//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-auth/go/revocation"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-testkit/go"
	"github.com/kumi-blocks/libs/kumi-testkit/go/authtest"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

func reserveAddr(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

func readStatus(t *testing.T, req *http.Request) int {
	t.Helper()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

// startReplica runs the API as the process does, on the revocations of topic, and answers the addresses of the API and
// of the probes.
func startReplica(t *testing.T, topic string) (string, string) {
	t.Helper()
	httpAddr, adminAddr := reserveAddr(t), reserveAddr(t)
	for key, value := range map[string]string{
		"RUN_MODE":              "api",
		"KURA_API_SURFACES":     "write,query",
		"DATABASE_URL":          shared.appURL,
		"DATABASE_SCHEMA":       productSchema,
		"KAFKA_BROKERS":         strings.Join(broker.Seeds, ","),
		"AUTH_REVOCATION_TOPIC": topic,
		"HTTP_ADDR":             httpAddr,
		"ADMIN_ADDR":            adminAddr,
		"OTEL_SDK_DISABLED":     "true",
		"SHUTDOWN_DRAIN_DELAY":  "0s",
	} {
		t.Setenv(key, value)
	}
	authtest.SetAuthEnv(t)
	verifier := setTenantsEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan error, 1)
	go func() { stopped <- bootstrap.Run(ctx, "test", bootstrap.WithLicenseVerifier(verifier)) }()
	t.Cleanup(func() {
		cancel()
		if err := <-stopped; err != nil {
			t.Errorf("kura stopped with error: %v", err)
		}
	})
	return httpAddr, adminAddr
}

func publishRevocations(t *testing.T, topic string, revocations ...revocation.Revocation) {
	t.Helper()
	producer, err := kgo.NewClient(kgo.SeedBrokers(broker.Seeds...))
	if err != nil {
		t.Fatal(err)
	}
	defer producer.Close()
	for _, revoked := range revocations {
		if err = producer.ProduceSync(context.Background(), revocation.BuildRecord(topic, ids.NewV7(), revoked, revocation.EventType)).FirstErr(); err != nil {
			t.Fatal(err)
		}
	}
}

func isReady(t *testing.T, adminAddr string) bool {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, "http://"+adminAddr+"/readyz", nil)
	return err == nil && readStatus(t, req) == http.StatusOK
}

// readChecks answers what each readiness check says, nil while the probes do not answer.
func readChecks(adminAddr string) map[string]string {
	resp, err := http.Get("http://" + adminAddr + "/readyz")
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	var body struct {
		Checks map[string]string `json:"checks"`
	}
	if err = json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil
	}
	return body.Checks
}

// listLedgersAs reads with a token issued a minute ago and answers the status.
func listLedgersAs(t *testing.T, httpAddr string, token authtest.Token) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, "http://"+httpAddr+"/kura/v1/ledgers", nil)
	if err != nil {
		t.Fatal(err)
	}
	token.TenantID, token.Scopes, token.IssuedAt = tenantA.ID, []string{string(httpkit.ScopeLedgersRead)}, time.Now().Add(-time.Minute)
	req.Header.Set("Authorization", "Bearer "+authtest.Default().SignToken(token))
	return readStatus(t, req)
}

func TestRevokedSubjectIsRefusedOnceTheReplicaIsReady(t *testing.T) {
	revokedSubject := "revoked-" + ids.NewV7().String()
	publishRevocations(t, revocation.DefaultTopic, revocation.Revocation{TenantID: tenantA.ID, Subject: revokedSubject, NotBefore: time.Now()})
	httpAddr, adminAddr := startReplica(t, revocation.DefaultTopic)
	testkit.WaitFor(t, "the replica to be ready after reading the revocations", func() bool { return isReady(t, adminAddr) })
	if got := listLedgersAs(t, httpAddr, authtest.Token{Subject: revokedSubject}); got != http.StatusUnauthorized {
		t.Errorf("revoked subject: status %d, want 401", got)
	}
	if got := listLedgersAs(t, httpAddr, authtest.Token{Subject: "still-valid"}); got != http.StatusOK {
		t.Errorf("other subject: status %d, want 200", got)
	}
}

// TestAReplicaWaitsForTheRevocationsAndThenFollowsThem: the replica takes no request before it reads the topic of Kagi's
// revocations, and then refuses the person and the app that the topic names while it runs.
func TestAReplicaWaitsForTheRevocationsAndThenFollowsThem(t *testing.T) {
	topic := "kagi.access.v1." + ids.NewV7().String()
	httpAddr, adminAddr := startReplica(t, topic)
	testkit.WaitFor(t, "the database check to pass", func() bool { return readChecks(adminAddr)["postgres"] == "ok" })
	if isReady(t, adminAddr) || !strings.Contains(readChecks(adminAddr)["access-guard"], topic) {
		t.Fatalf("checks without the topic = %v, want the replica to wait for %s", readChecks(adminAddr), topic)
	}
	if err := broker.CreateTopics(context.Background(), topicPartitions, topic); err != nil {
		t.Fatal(err)
	}
	testkit.WaitFor(t, "the replica to read the topic", func() bool { return isReady(t, adminAddr) })

	person := authtest.Token{Subject: "person-revoked", ClientID: "console", AuthMethods: []string{"pwd"}}
	app := authtest.Token{Subject: "robot-revoked", ClientID: "robot-revoked"}
	other := authtest.Token{Subject: "person-other", ClientID: "console", AuthMethods: []string{"pwd"}}
	for _, token := range []authtest.Token{person, app, other} {
		if got := listLedgersAs(t, httpAddr, token); got != http.StatusOK {
			t.Fatalf("%s before the revocation: status %d", token.Subject, got)
		}
	}
	publishRevocations(t, topic, revocation.Revocation{TenantID: tenantA.ID, Subject: person.Subject, NotBefore: time.Now()},
		revocation.Revocation{TenantID: tenantA.ID, ClientID: app.ClientID, NotBefore: time.Now()})
	for _, token := range []authtest.Token{person, app} {
		testkit.WaitFor(t, token.Subject+" to be refused", func() bool { return listLedgersAs(t, httpAddr, token) == http.StatusUnauthorized })
	}
	if got := listLedgersAs(t, httpAddr, other); got != http.StatusOK {
		t.Fatalf("another person: status %d", got)
	}
}
