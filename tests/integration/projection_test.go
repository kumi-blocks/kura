//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/kura/internal/errcodes"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	testkit "github.com/kumi-blocks/libs/kumi-testkit/go"
	"github.com/kumi-blocks/libs/kumi-testkit/go/authtest"
	"github.com/kumi-blocks/libs/kumi-testkit/go/kafkatest"
	"github.com/kumi-blocks/libs/kumi-testkit/go/outagetest"

	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
	"github.com/kumi-blocks/kura/internal/projection/projector"
)

const projectionWait = 60 * time.Second

type kuraClient struct {
	t       *testing.T
	baseURL string
	tenant  tenancy.Tenant
}

type kuraResponse struct {
	status  int
	body    []byte
	headers http.Header
}

// startKura runs the whole service in this process: both API surfaces and both workers.
func startKura(t *testing.T) string {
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
		"RUN_MODE":               "all",
		"KURA_API_SURFACES":      "write,query",
		"KURA_WORKERS":           "relay,projector,closing",
		"KURA_CLOSING_INTERVAL":  "200ms",
		"KURA_CLOSING_DELAY":     "0s",
		"DATABASE_URL":           shared.appURL,
		"KURA_JOBS_DATABASE_URL": shared.jobsURL,
		"DATABASE_SCHEMA":        productSchema,
		"KAFKA_BROKERS":          strings.Join(broker.Seeds, ","),
		"HTTP_ADDR":              addr,
		"ADMIN_ADDR":             "127.0.0.1:0",
		"OTEL_SDK_DISABLED":      "true",
		"SHUTDOWN_DRAIN_DELAY":   "0s",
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

func newKuraClient(t *testing.T, baseURL string) *kuraClient {
	t.Helper()
	return &kuraClient{t: t, baseURL: baseURL, tenant: tenantA}
}

func (c *kuraClient) send(method, path string, body any) kuraResponse {
	c.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			c.t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.baseURL+path, reader)
	if err != nil {
		c.t.Fatal(err)
	}
	setToken(req, c.tenant)
	req.Header.Set("Content-Type", "application/json")
	if method == http.MethodPost && strings.HasPrefix(path, "/kura/v1/transactions") {
		req.Header.Set("Idempotency-Key", ids.NewV7().String())
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	return kuraResponse{status: resp.StatusCode, body: raw, headers: resp.Header}
}

func (c *kuraClient) expect(response kuraResponse, status int, dst any) {
	c.t.Helper()
	if response.status != status {
		c.t.Fatalf("status = %d, want %d: %s", response.status, status, response.body)
	}
	if dst != nil {
		if err := json.Unmarshal(response.body, dst); err != nil {
			c.t.Fatal(err)
		}
	}
}

func (c *kuraClient) createAccounts(asset string) (source, destination apitypes.Account) {
	c.t.Helper()
	var ledger apitypes.Ledger
	c.expect(c.send(http.MethodPost, "/kura/v1/ledgers", map[string]any{"name": "projection-" + ids.NewV7().String()}), http.StatusCreated, &ledger)
	c.expect(c.send(http.MethodPost, "/kura/v1/assets", map[string]any{"code": asset, "name": asset, "scale": 2}), http.StatusCreated, nil)
	c.expect(c.send(http.MethodPost, "/kura/v1/accounts", map[string]any{
		"ledger_id": ledger.ID, "alias": "source-" + asset, "name": "Source", "allow_overdraft": true,
	}), http.StatusCreated, &source)
	c.expect(c.send(http.MethodPost, "/kura/v1/accounts", map[string]any{
		"ledger_id": ledger.ID, "alias": "destination-" + asset, "name": "Destination",
	}), http.StatusCreated, &destination)
	return source, destination
}

func (c *kuraClient) transfer(ledgerID apitypes.ID, from, to apitypes.Account, asset, amount string) apitypes.Transaction {
	c.t.Helper()
	var transaction apitypes.Transaction
	c.expect(c.send(http.MethodPost, "/kura/v1/transactions", map[string]any{
		"ledger_id":   ledgerID,
		"description": "transfer " + amount,
		"legs": []map[string]any{
			{"account_id": from.ID, "direction": "debit", "amount": amount, "asset": asset},
			{"account_id": to.ID, "direction": "credit", "amount": amount, "asset": asset},
		},
	}), http.StatusCreated, &transaction)
	return transaction
}

func (c *kuraClient) readStatement(accountID apitypes.ID, query url.Values) apitypes.StatementList {
	c.t.Helper()
	var list apitypes.StatementList
	c.expect(c.send(http.MethodGet, "/kura/v1/accounts/"+accountID.String()+"/statement?"+query.Encode(), nil), http.StatusOK, &list)
	return list
}

func TestProjectionServesWhatTheLedgerWrote(t *testing.T) {
	client := newKuraClient(t, startKura(t))
	asset := "P" + strings.ToUpper(strings.ReplaceAll(ids.NewV7().String(), "-", "")[20:32])
	source, destination := client.createAccounts(asset)

	first := client.transfer(source.LedgerID, source, destination, asset, "1000")
	second := client.transfer(source.LedgerID, source, destination, asset, "2000")
	third := client.transfer(source.LedgerID, source, destination, asset, "3000")
	lastVersion := *third.Entries[1].Version
	if third.Entries[1].AccountID != destination.ID || lastVersion != 3 {
		t.Fatalf("unexpected entries of the third transaction: %+v", third.Entries)
	}
	statementPath := "/kura/v1/accounts/" + destination.ID.String() + "/statement?asset=" + asset

	t.Run("min_version not reached answers 409 with Retry-After", func(t *testing.T) {
		assertProjectionBehind(t, client, statementPath)
	})

	testkit.WaitFor(t, "the projection of the third transaction", func() bool {
		return client.send(http.MethodGet, statementPath+fmt.Sprintf("&min_version=%d", lastVersion), nil).status == http.StatusOK
	})

	t.Run("statement pages with the cursor", func(t *testing.T) {
		assertStatementVersions(t, client, destination.ID, asset, []int64{3, 2, 1})
	})
	t.Run("balance now and at a past date", func(t *testing.T) {
		assertBalanceHistory(t, client, destination.ID, asset, first, second)
	})
	t.Run("transaction by id", func(t *testing.T) {
		var got apitypes.Transaction
		client.expect(client.send(http.MethodGet, "/kura/v1/transactions/"+second.ID.String()+"?min_version=1", nil), http.StatusOK, &got)
		if got.ID != second.ID || len(got.Entries) != 2 || *got.Entries[1].BalanceAfter != "3000" {
			t.Errorf("transaction = %+v", got)
		}
	})
	t.Run("a redelivered event does not duplicate the statement", func(t *testing.T) {
		redeliverTransactionEvent(t, first.ID.String())
		assertStatementVersions(t, client, destination.ID, asset, []int64{3, 2, 1})
		assertCurrentBalance(t, client, destination.ID, asset, "6000")
	})
	t.Run("reproject rebuilds the same read model", func(t *testing.T) {
		var out bytes.Buffer
		if err := bootstrap.Reproject(context.Background(), []string{"--tenant", client.tenant.ID.String()}, &out); err != nil {
			t.Fatalf("reproject: %v\n%s", err, out.String())
		}
		assertStatementVersions(t, client, destination.ID, asset, []int64{3, 2, 1})
		assertCurrentBalance(t, client, destination.ID, asset, "6000")
	})
}

func TestTheProjectorOutlivesAnOutageOfTheReadDatabase(t *testing.T) {
	const outage = 8 * time.Second
	proxy, proxiedURL := outagetest.StartForURL(t, shared.appURL)
	t.Setenv("READ_DATABASE_URL", proxiedURL)
	client := newKuraClient(t, startKura(t))
	asset := "O" + strings.ToUpper(strings.ReplaceAll(ids.NewV7().String(), "-", "")[20:32])
	source, destination := client.createAccounts(asset)
	client.transfer(source.LedgerID, source, destination, asset, "1000")
	statementPath := "/kura/v1/accounts/" + destination.ID.String() + "/statement?asset=" + asset
	waitForVersion := func(version int) {
		testkit.WaitFor(t, fmt.Sprintf("the projection of version %d", version), func() bool {
			return client.send(http.MethodGet, statementPath+fmt.Sprintf("&min_version=%d", version), nil).status == http.StatusOK
		})
	}
	waitForVersion(1)

	proxy.Cut()
	client.transfer(source.LedgerID, source, destination, asset, "2000")
	client.transfer(source.LedgerID, source, destination, asset, "4000")
	time.Sleep(outage)
	proxy.Restore()

	waitForVersion(3)
	assertStatementVersions(t, client, destination.ID, asset, []int64{3, 2, 1})
	assertCurrentBalance(t, client, destination.ID, asset, "7000")
}

func assertProjectionBehind(t *testing.T, client *kuraClient, statementPath string) {
	t.Helper()
	response := client.send(http.MethodGet, statementPath+"&min_version=999", nil)
	var problem errs.Problem
	client.expect(response, http.StatusConflict, &problem)
	if problem.Code != errcodes.MinVersionNotReached.Code || response.headers.Get("Retry-After") == "" {
		t.Fatalf("want KURA-0026 with Retry-After, got %s %q", response.body, response.headers.Get("Retry-After"))
	}
	client.expect(client.send(http.MethodGet, "/kura/v1/transactions/"+ids.NewV7().String()+"?min_version=1", nil), http.StatusConflict, nil)
	client.expect(client.send(http.MethodGet, "/kura/v1/transactions/"+ids.NewV7().String(), nil), http.StatusNotFound, nil)
}

func assertCurrentBalance(t *testing.T, client *kuraClient, accountID apitypes.ID, asset, posted string) {
	t.Helper()
	var now apitypes.Balance
	client.expect(client.send(http.MethodGet, "/kura/v1/accounts/"+accountID.String()+"/balances/"+asset+"?min_version=3", nil), http.StatusOK, &now)
	if now.Posted != posted || now.Available != posted || now.Version != 3 {
		t.Errorf("current balance = %+v, want posted %s at version 3", now, posted)
	}
}

func assertBalanceHistory(t *testing.T, client *kuraClient, accountID apitypes.ID, asset string, first, second apitypes.Transaction) {
	t.Helper()
	assertCurrentBalance(t, client, accountID, asset, "6000")
	at := url.QueryEscape(first.CreatedAt.Format(time.RFC3339Nano))
	var past apitypes.Balance
	client.expect(client.send(http.MethodGet, "/kura/v1/accounts/"+accountID.String()+"/balances/"+asset+"?at="+at, nil), http.StatusOK, &past)
	if past.Posted != "1000" || past.Version != 1 {
		t.Errorf("balance at %s = %+v, want posted 1000 at version 1", first.CreatedAt, past)
	}
	var list apitypes.BalanceList
	client.expect(client.send(http.MethodGet, "/kura/v1/accounts/"+accountID.String()+"/balances?at="+at, nil), http.StatusOK, &list)
	if len(list.Data) != 1 || list.Data[0].Posted != "1000" {
		t.Errorf("balances at %s = %+v", first.CreatedAt, list.Data)
	}
	before := client.readStatement(accountID, url.Values{
		"asset": {asset}, "to": {second.CreatedAt.Format(time.RFC3339Nano)}, "limit": {"1"},
	})
	if len(before.Data) != 1 || before.Data[0].BalanceAfter != "1000" {
		t.Errorf("statement before the second transaction = %+v", before.Data)
	}
}

func assertStatementVersions(t *testing.T, client *kuraClient, accountID apitypes.ID, asset string, want []int64) {
	t.Helper()
	var got []int64
	query := url.Values{"asset": {asset}, "limit": {"2"}}
	for pages := 0; ; pages++ {
		list := client.readStatement(accountID, query)
		for _, entry := range list.Data {
			got = append(got, entry.Version)
		}
		if !list.Page.HasMore {
			break
		}
		if list.Page.NextCursor == nil || pages > len(want) {
			t.Fatalf("bad page %+v", list.Page)
		}
		query.Set("cursor", *list.Page.NextCursor)
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("statement versions = %v, want %v", got, want)
	}
}

// redeliverTransactionEvent publishes again the record of a transaction, as an at-least-once relay
// would, and waits until the projector has committed past it.
func redeliverTransactionEvent(t *testing.T, transactionID string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), projectionWait)
	defer cancel()
	reader, err := kgo.NewClient(kgo.SeedBrokers(broker.Seeds...), kgo.ConsumeTopics("kura.transaction.v1"),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	var original *kgo.Record
	for original == nil {
		fetches := reader.PollFetches(ctx)
		if ctx.Err() != nil {
			t.Fatal("transaction record not found")
		}
		fetches.EachRecord(func(record *kgo.Record) {
			if kafkatest.ReadHeader(record, cloudevent.HeaderSubject) == transactionID {
				original = record
			}
		})
	}
	copied := &kgo.Record{Topic: original.Topic, Key: original.Key, Value: original.Value, Headers: original.Headers}
	if err := reader.ProduceSync(ctx, copied).FirstErr(); err != nil {
		t.Fatal(err)
	}
	admin := kadm.NewClient(reader)
	testkit.WaitFor(t, "the projector to commit past the redelivered record", func() bool {
		offsets, err := admin.FetchOffsets(ctx, projector.ConsumerName)
		if err != nil {
			return false
		}
		committed, ok := offsets.Lookup(copied.Topic, copied.Partition)
		return ok && committed.At > copied.Offset
	})
}
