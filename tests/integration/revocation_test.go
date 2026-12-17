//go:build integration

package integration

import (
	"context"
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

func TestRevokedSubjectIsRefusedOnceTheReplicaIsReady(t *testing.T) {
	ctx := context.Background()
	tenant := sharedTenants.FindTenant(t, tenantSchemaA)
	revokedSubject := "revoked-" + ids.NewV7().String()
	producer, err := kgo.NewClient(kgo.SeedBrokers(broker.Seeds...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(producer.Close)
	record := revocation.BuildRecord(revocation.DefaultTopic, ids.NewV7(),
		revocation.Revocation{TenantID: tenant.ID, Subject: revokedSubject, NotBefore: time.Now()}, revocation.EventType+".v1")
	if err := producer.ProduceSync(ctx, record).FirstErr(); err != nil {
		t.Fatal(err)
	}

	httpAddr, adminAddr := reserveAddr(t), reserveAddr(t)
	for key, value := range map[string]string{
		"RUN_MODE":             "api",
		"KURA_API_SURFACES":    "write,query",
		"DATABASE_URL":         shared.appURL,
		"TENANCY_MODE":         string(sharedTenancy.Mode),
		"TENANCY_TENANTS":      sharedTenancy.Tenants,
		"KAFKA_BROKERS":        strings.Join(broker.Seeds, ","),
		"HTTP_ADDR":            httpAddr,
		"ADMIN_ADDR":           adminAddr,
		"OTEL_SDK_DISABLED":    "true",
		"SHUTDOWN_DRAIN_DELAY": "0s",
	} {
		t.Setenv(key, value)
	}
	authtest.SetAuthEnv(t)
	verifier := setLicenseEnv(t, time.Now().Add(24*time.Hour))
	runCtx, cancel := context.WithCancel(ctx)
	stopped := make(chan error, 1)
	go func() { stopped <- bootstrap.Run(runCtx, "test", bootstrap.WithLicenseVerifier(verifier)) }()
	t.Cleanup(func() {
		cancel()
		if err := <-stopped; err != nil {
			t.Errorf("kura stopped with error: %v", err)
		}
	})

	testkit.WaitFor(t, "the replica to be ready after reading the revocations", func() bool {
		req, err := http.NewRequest(http.MethodGet, "http://"+adminAddr+"/readyz", nil)
		return err == nil && readStatus(t, req) == http.StatusOK
	})

	listLedgers := func(subject string) int {
		req, err := http.NewRequest(http.MethodGet, "http://"+httpAddr+"/kura/v1/ledgers", nil)
		if err != nil {
			t.Fatal(err)
		}
		token := authtest.Default().SignToken(authtest.Token{
			TenantID: tenant.ID, Subject: subject, IssuedAt: time.Now().Add(-time.Minute),
			Scopes: []string{string(httpkit.ScopeLedgersRead)},
		})
		req.Header.Set("Authorization", "Bearer "+token)
		return readStatus(t, req)
	}
	if got := listLedgers(revokedSubject); got != http.StatusUnauthorized {
		t.Errorf("revoked subject: status %d, want 401", got)
	}
	if got := listLedgers("still-valid"); got != http.StatusOK {
		t.Errorf("other subject: status %d, want 200", got)
	}
}
