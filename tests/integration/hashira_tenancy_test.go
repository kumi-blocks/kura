//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/hashira"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/kumi-blocks/libs/kumi-testkit/go"
	"github.com/kumi-blocks/libs/kumi-testkit/go/authtest"
	tenantsrest "github.com/kumi-blocks/libs/kumi-hashira-client/go/tenants/v1/rest"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

const (
	operatorToken  = "operator-token"
	platformTenant = "01990000-0000-7000-8000-000000000001"
)

type fakeHashira struct {
	t      *testing.T
	server *httptest.Server
	calls  atomic.Int64

	mu           sync.Mutex
	tenants      map[ids.UUID]tenantsrest.Tenant
	cacheControl string
	failWith     int
	ifNoneMatch  string
}

func startFakeHashira(t *testing.T) *fakeHashira {
	t.Helper()
	f := &fakeHashira{t: t, tenants: map[ids.UUID]tenantsrest.Tenant{}, cacheControl: "private, max-age=60"}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /oauth2/token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil || r.PostForm.Get("scope") != hashira.DefaultScope || r.PostForm.Get("audience") != hashira.DefaultAudience {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"` + operatorToken + `","token_type":"Bearer","expires_in":3600}`))
	})
	mux.HandleFunc("GET /v1/tenants/{tenant_id}/placements/{block}", f.servePlacement)
	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeHashira) servePlacement(w http.ResponseWriter, r *http.Request) {
	f.calls.Add(1)
	if r.Header.Get("Authorization") != "Bearer "+operatorToken {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	f.mu.Lock()
	id, _ := ids.Parse(r.PathValue("tenant_id"))
	tenant, ok := f.tenants[id]
	failWith, cacheControl := f.failWith, f.cacheControl
	f.ifNoneMatch = r.Header.Get("If-None-Match")
	f.mu.Unlock()
	if failWith != 0 {
		w.WriteHeader(failWith)
		return
	}
	placement, hasBlock := tenant.Placements[r.PathValue("block")]
	if !ok || !hasBlock {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"type":"about:blank","title":"Resource not found","status":404,"code":"KUMI-0005"}`))
		return
	}
	etag := `"` + strconv.FormatInt(tenant.Version, 10) + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", cacheControl)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	err := json.NewEncoder(w).Encode(tenantsrest.TenantPlacementView{
		TenantId: tenant.Id, Block: r.PathValue("block"), Contracted: true, Status: tenant.Status, Mode: tenant.Mode, Placement: placement, Version: tenant.Version,
	})
	if err != nil {
		f.t.Errorf("encode placement: %v", err)
	}
}

func (f *fakeHashira) put(t tenantsrest.Tenant) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tenants[ids.UUID(t.Id)] = t
}

func (f *fakeHashira) set(cacheControl string, failWith int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cacheControl, f.failWith = cacheControl, failWith
}

func (f *fakeHashira) readIfNoneMatch() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ifNoneMatch
}

func buildHashiraTenant(tenant tenancy.Tenant, version int64, status tenantsrest.TenantStatus) tenantsrest.Tenant {
	database := "kura_shared"
	return tenantsrest.Tenant{
		Id: tenantsrest.Id(tenant.ID), Name: tenant.Resources.Schema, Mode: tenantsrest.Shared, Status: status, Version: version,
		Entitlements: tenantsrest.Entitlements{Modules: []string{"kura"}},
		Placements:   tenantsrest.TenantPlacements{"kura": {Schema: tenant.Resources.Schema, TopicPrefix: "kura.", Database: &database}},
	}
}

func startKuraOnHashira(t *testing.T, f *fakeHashira, overrides map[string]string) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"RUN_MODE":                          "api",
		"KURA_API_SURFACES":                 "write,query",
		"DATABASE_URL":                      shared.appURL,
		"TENANCY_SOURCE":                    "hashira",
		"TENANCY_MODE":                      "shared",
		"TENANCY_HASHIRA_URL":               f.server.URL,
		"TENANCY_HASHIRA_TOKEN_URL":         f.server.URL + "/oauth2/token",
		"TENANCY_HASHIRA_CLIENT_ID":         "core-kura",
		"TENANCY_HASHIRA_CLIENT_SECRET":     "dev",
		"TENANCY_HASHIRA_FAILURE_THRESHOLD": "2",
		"TENANCY_HASHIRA_OPEN_FOR":          "1h",
		"KAFKA_BROKERS":                     strings.Join(broker.Seeds, ","),
		"HTTP_ADDR":                         addr,
		"ADMIN_ADDR":                        "127.0.0.1:0",
		"OTEL_SDK_DISABLED":                 "true",
		"SHUTDOWN_DRAIN_DELAY":              "0s",
	} {
		t.Setenv(key, value)
	}
	for key, value := range overrides {
		t.Setenv(key, value)
	}
	authtest.SetAuthEnv(t)
	verifier := setLicenseEnv(t, time.Now().Add(24*time.Hour))
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan error, 1)
	go func() { stopped <- bootstrap.Run(ctx, "test", bootstrap.WithLicenseVerifier(verifier)) }()
	t.Cleanup(func() {
		cancel()
		if err := <-stopped; err != nil {
			t.Errorf("kura stopped with error: %v", err)
		}
	})
	baseURL := "http://" + addr
	testkit.WaitFor(t, "the http api", func() bool {
		resp, err := http.Get(baseURL + "/")
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusNotFound
	})
	return baseURL
}

func listLedgers(t *testing.T, baseURL string, tenantID ids.UUID) (int, errs.Code) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, baseURL+"/kura/v1/ledgers", nil)
	if err != nil {
		t.Fatal(err)
	}
	authtest.SetToken(req, tenantID, string(httpkit.ScopeLedgersRead))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var problem errs.Problem
	_ = json.NewDecoder(resp.Body).Decode(&problem)
	return resp.StatusCode, problem.Code
}

func publishTenantEvent(t *testing.T, producer *kgo.Client, tenant tenantsrest.Tenant, verb string) {
	t.Helper()
	platformTenantID, err := ids.Parse(platformTenant)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(tenant)
	if err != nil {
		t.Fatal(err)
	}
	record, err := cloudevent.BuildRecord("kumi/platform-hashira", outbox.Message{
		ID: ids.NewV7(), TenantID: platformTenantID, AggregateType: "tenant", AggregateID: ids.UUID(tenant.Id).String(),
		AggregateVersion: tenant.Version, EventType: "hashira.tenant." + verb + ".v1", Topic: hashira.DefaultTopic, Payload: payload, CreatedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := producer.ProduceSync(context.Background(), record).FirstErr(); err != nil {
		t.Fatal(err)
	}
}

func TestKuraResolvesTenantsThroughHashira(t *testing.T) {
	if err := broker.CreateTopics(context.Background(), topicPartitions, hashira.DefaultTopic); err != nil && !strings.Contains(err.Error(), "TOPIC_ALREADY_EXISTS") {
		t.Fatal(err)
	}
	producer, err := kgo.NewClient(kgo.SeedBrokers(broker.Seeds...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(producer.Close)
	f := startFakeHashira(t)
	tenantA := sharedTenants.FindTenant(t, tenantSchemaA)
	tenantB := sharedTenants.FindTenant(t, tenantSchemaB)
	f.put(buildHashiraTenant(tenantA, 1, tenantsrest.Active))
	f.set("private, max-age=2", 0)
	baseURL := startKuraOnHashira(t, f, nil)

	expect := func(tenantID ids.UUID, wantStatus int, wantCode errs.Code) {
		t.Helper()
		if status, code := listLedgers(t, baseURL, tenantID); status != wantStatus || code != wantCode {
			t.Fatalf("status = %d code = %q, want %d %q", status, code, wantStatus, wantCode)
		}
	}
	waitFor := func(what string, tenantID ids.UUID, wantStatus int, wantCode errs.Code) {
		t.Helper()
		testkit.WaitFor(t, what, func() bool {
			status, code := listLedgers(t, baseURL, tenantID)
			return status == wantStatus && code == wantCode
		})
	}

	t.Run("cache hit", func(t *testing.T) {
		expect(tenantA.ID, http.StatusOK, "")
		expect(tenantA.ID, http.StatusOK, "")
		if calls := f.calls.Load(); calls != 1 {
			t.Fatalf("hashira calls = %d, want 1", calls)
		}
	})

	t.Run("etag revalidation", func(t *testing.T) {
		time.Sleep(2100 * time.Millisecond)
		expect(tenantA.ID, http.StatusOK, "")
		if calls, inm := f.calls.Load(), f.readIfNoneMatch(); calls != 2 || inm != `"1"` {
			t.Fatalf("hashira calls = %d If-None-Match = %q, want 2 and \"1\"", calls, inm)
		}
	})

	t.Run("invalidation by event refuses a suspended tenant", func(t *testing.T) {
		f.set("private, max-age=3600", 0)
		suspended := buildHashiraTenant(tenantA, 2, tenantsrest.Suspended)
		f.put(suspended)
		publishTenantEvent(t, producer, suspended, "updated")
		waitFor("the suspension to reach kura", tenantA.ID, http.StatusUnauthorized, errs.TenantNotResolved.Code)

		active := buildHashiraTenant(tenantA, 3, tenantsrest.Active)
		f.put(active)
		publishTenantEvent(t, producer, active, "updated")
		waitFor("the reactivation to reach kura", tenantA.ID, http.StatusOK, "")
	})

	t.Run("new tenant is served without restart", func(t *testing.T) {
		expect(tenantB.ID, http.StatusUnauthorized, errs.TenantNotResolved.Code)
		created := buildHashiraTenant(tenantB, 1, tenantsrest.Active)
		f.put(created)
		publishTenantEvent(t, producer, created, "created")
		waitFor("the new tenant to be served", tenantB.ID, http.StatusOK, "")
	})

	t.Run("open breaker serves the cache and fails fast for unknown tenants", func(t *testing.T) {
		f.set("no-cache", 0)
		renamed := buildHashiraTenant(tenantA, 4, tenantsrest.Active)
		f.put(renamed)
		before := f.calls.Load()
		publishTenantEvent(t, producer, renamed, "updated")
		testkit.WaitFor(t, "the event to send kura back to hashira", func() bool {
			status, _ := listLedgers(t, baseURL, tenantA.ID)
			return status == http.StatusOK && f.calls.Load() > before
		})
		f.set("no-cache", http.StatusServiceUnavailable)
		expect(tenantA.ID, http.StatusOK, "")
		expect(tenantA.ID, http.StatusOK, "")
		callsWhenOpened := f.calls.Load()

		expect(tenantA.ID, http.StatusOK, "")
		expect(ids.NewV7(), http.StatusServiceUnavailable, errs.Unavailable.Code)
		if calls := f.calls.Load(); calls != callsWhenOpened {
			t.Fatalf("hashira calls = %d, want %d while the breaker is open", calls, callsWhenOpened)
		}
	})
}
