//go:build integration && load

package load

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	pgstore "github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/kumi-blocks/libs/kumi-testkit/go/authtest"
	"github.com/kumi-blocks/libs/kumi-testkit/go/tenanttest"

	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

const (
	accountCount = 10_000
	// poolConns is the default of DATABASE_MAX_CONNS.
	poolConns = 10
	amount    = 10
)

// traffic says which transactions debit the one contended account. The others never share an account with a
// transaction in flight.
type traffic struct {
	name        string
	isContended func(n int64) bool
	// hasNeighbor puts the contended account in another tenant, which shares only the pool with the rest.
	hasNeighbor bool
	rates       []float64
}

type book struct {
	tenant   tenancy.Tenant
	ledgerID ids.UUID
	hot      ids.UUID
	accounts []ids.UUID
	posted   atomic.Int64
	debited  atomic.Int64
}

type scenario struct {
	traffic
	router http.Handler
	pool   *pgxpool.Pool
	db     *pgstore.DB
	// contended and distinct are the same book without a neighbor.
	contended *book
	distinct  *book
	sent      atomic.Int64
	closed    []run
	open      map[float64][]run
}

// slowConn adds a round trip of network to each message pgx sends: the container is on loopback.
type slowConn struct {
	net.Conn
	roundTrip time.Duration
}

func (c slowConn) Write(b []byte) (int, error) {
	time.Sleep(c.roundTrip)
	return c.Conn.Write(b)
}

func openPool(t *testing.T, roundTrip time.Duration) *pgxpool.Pool {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(server.AppURL)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = poolConns
	if roundTrip > 0 {
		cfg.ConnConfig.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, dialErr := (&net.Dialer{}).DialContext(ctx, network, addr)
			return slowConn{Conn: conn, roundTrip: roundTrip}, dialErr
		}
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

type activeLicense struct{}

func (activeLicense) RequireActive(context.Context) error { return nil }

func newScenario(t *testing.T, kind traffic, roundTrip time.Duration) *scenario {
	t.Helper()
	pool := openPool(t, roundTrip)
	db := pgstore.NewDB(pool, pgstore.WithSchema(productSchema, "ledger", "catalog", "holders"))
	s := &scenario{traffic: kind, pool: pool, db: db, open: map[float64][]run{}}
	s.distinct = s.openBook(t)
	s.contended = s.distinct
	if kind.hasNeighbor {
		s.contended = s.openBook(t)
	}
	gate, err := tenants.BuildGate()
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.DiscardHandler)
	s.router, err = bootstrap.NewAPIRouter(bootstrap.APIRouterConfig{
		Routes: bootstrap.ListWriteRoutes(db, activeLicense{}, logger), Verifier: authtest.NewVerifier(), Resolver: gate,
		DocsMode: httpkit.DocsOff, Logger: logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// openBook opens every balance at zero, so that no measured transaction pays for the creation of one.
func (s *scenario) openBook(t *testing.T) *book {
	t.Helper()
	b := &book{tenant: tenants.AddTenant(tenanttest.NewTenant()), ledgerID: ids.NewV7(), hot: ids.NewV7()}
	for range accountCount {
		b.accounts = append(b.accounts, ids.NewV7())
	}
	all := append([]ids.UUID{b.hot}, b.accounts...)
	s.runInTx(t, b.tenant, func(ctx context.Context, tx pgx.Tx) error {
		for _, step := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO ledgers (id, tenant_id, name) VALUES ($1, $2, 'load')`, []any{b.ledgerID, b.tenant.ID}},
			{`INSERT INTO assets (id, tenant_id, code, name, scale) VALUES ($1, $2, 'BRL', 'Real', 2)`, []any{ids.NewV7(), b.tenant.ID}},
			{`INSERT INTO accounts (id, tenant_id, ledger_id, alias, allow_overdraft) SELECT id, $1, $2, '@' || id, true FROM unnest($3::uuid[]) id`, []any{b.tenant.ID, b.ledgerID, all}},
			{`INSERT INTO balance_keys (id, tenant_id, account_id, asset_code, key) SELECT uuidv7(), $1, id, 'BRL', 'default' FROM unnest($2::uuid[]) id`, []any{b.tenant.ID, all}},
			{`INSERT INTO balances (account_id, asset_code, balance_key, tenant_id) SELECT id, 'BRL', 'default', $1 FROM unnest($2::uuid[]) id`, []any{b.tenant.ID, all}},
		} {
			if _, err := tx.Exec(ctx, step.sql, step.args...); err != nil {
				return fmt.Errorf("%s: %w", step.sql, err)
			}
		}
		return nil
	})
	return b
}

func (s *scenario) runInTx(t *testing.T, tenant tenancy.Tenant, fn pgstore.TxFunc) {
	t.Helper()
	if err := s.db.InTx(tenancy.WithTenant(context.Background(), tenant), fn); err != nil {
		t.Fatal(err)
	}
}

type call struct {
	request   *http.Request
	book      *book
	contended bool
}

// buildCall signs the token and the DPoP proof, which is work of the client and stays out of the latency.
func (s *scenario) buildCall() call {
	n := s.sent.Add(1)
	contended := s.isContended(n)
	b := s.distinct
	if contended {
		b = s.contended
	}
	from, to := b.accounts[n%accountCount], b.accounts[(n+accountCount/2)%accountCount]
	if contended {
		from = b.hot
	}
	body := fmt.Sprintf(`{"ledger_id":"%s","description":"Transfer","legs":[%s,%s]}`, b.ledgerID, buildLeg(from, "debit"), buildLeg(to, "credit"))
	req := httptest.NewRequest(http.MethodPost, "/kura/v1/transactions", strings.NewReader(body))
	req.Header.Set("Idempotency-Key", "k"+strconv.FormatInt(n, 10))
	authtest.SetBoundToken(req, b.tenant.ID, string(httpkit.ScopeTransactionsWrite))
	return call{request: req, book: b, contended: contended}
}

func buildLeg(account ids.UUID, direction string) string {
	return fmt.Sprintf(`{"account_id":"%s","direction":"%s","amount":"%d","asset":"BRL"}`, account, direction, amount)
}

// send answers the reason of a refusal, or nothing when the transaction was posted.
func (s *scenario) send(c call) string {
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, c.request)
	if rec.Code == http.StatusCreated {
		c.book.posted.Add(1)
		if c.contended {
			c.book.debited.Add(1)
		}
		return ""
	}
	var problem errs.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
		return strconv.Itoa(rec.Code)
	}
	return fmt.Sprintf("%d %s", rec.Code, problem.Code)
}

// requireEveryPosting proves that the work happened: each 201 has its transaction, its entries, its event and its
// place in the balances, and nothing else does.
func (s *scenario) requireEveryPosting(t *testing.T, b *book) {
	t.Helper()
	posted := b.posted.Load()
	want := [5]int64{posted, 2 * posted, posted, 0, -amount * b.debited.Load()}
	var got [5]int64
	s.runInTx(t, b.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM transactions), (SELECT count(*) FROM entries), (SELECT count(*) FROM outbox),
(SELECT sum(posted) FROM balances)::bigint, (SELECT posted FROM balances WHERE account_id = $1)`, b.hot).
			Scan(&got[0], &got[1], &got[2], &got[3], &got[4])
	})
	if got != want {
		t.Fatalf("%s: transactions, entries, events, sum of the balances and contended balance are %v, want %v", s.name, got, want)
	}
}

func (s *scenario) listBooks() []*book {
	if s.contended == s.distinct {
		return []*book{s.distinct}
	}
	return []*book{s.distinct, s.contended}
}
