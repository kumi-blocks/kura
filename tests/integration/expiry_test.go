//go:build integration

package integration

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	ledgerpg "github.com/kumi-blocks/kura/internal/ledger/adapters/postgres"
	"github.com/kumi-blocks/kura/internal/ledger/command"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/kura/internal/ledger/expiry"
	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
)

func newExpiryRunner(t *testing.T) *expiry.Runner {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), shared.appURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	db := postgres.NewDB(pool, postgres.WithSchema(productSchema, "ledger", "catalog"))
	recorder, err := expiry.NewMetricRecorder(sdkmetric.NewMeterProvider())
	if err != nil {
		t.Fatal(err)
	}
	c := clock.System()
	runner, err := expiry.NewRunner(expiry.Options{
		Expire: command.NewExpireHolds(bootstrap.NewPostingStore(db), c), Batch: 100, Recorder: recorder, Clock: c, Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	return runner
}

func (h *holdAPI) placeShortHold(ttl time.Duration) (id string, deadline time.Time) {
	h.t.Helper()
	hold := h.placeHold(`,"expires_at":"` + time.Now().Add(ttl).UTC().Format(time.RFC3339Nano) + `"`)
	return hold.ID.String(), *hold.ExpiresAt
}

func (h *holdAPI) readHoldState(id string) string {
	h.t.Helper()
	tx := beginScoped(h.t, connect(h.t, shared.appURL), productSchema, h.tenant.ID.String())
	var status, reason string
	if err := tx.QueryRow(context.Background(), `SELECT status, coalesce(cancel_reason, '') FROM holds WHERE id = $1`, id).Scan(&status, &reason); err != nil {
		h.t.Fatal(err)
	}
	if reason != "" {
		return status + "/" + reason
	}
	return status
}

func TestExpiryWorkerCancelsAnUntouchedHoldInItsOwnTenantOnly(t *testing.T) {
	h := newHoldAPI(t)
	runner := newExpiryRunner(t)
	id, deadline := h.placeShortHold(300 * time.Millisecond)
	if posted, onHold, _ := h.readBalance(h.payer); posted != 1000 || onHold != 300 {
		t.Fatalf("payer before expiry: %d posted, %d on hold", posted, onHold)
	}
	time.Sleep(time.Until(deadline) + 50*time.Millisecond)

	other := tenantA
	if err := runner.ExpireTenant(context.Background(), other); err != nil {
		t.Fatalf("expire tenant a: %v", err)
	}
	if status := h.readHoldState(id); status != string(domain.HoldStatusPending) {
		t.Fatalf("expiry of another tenant made the hold %s", status)
	}

	if err := runner.ExpireTenant(context.Background(), h.tenant); err != nil {
		t.Fatalf("expire tenant b: %v", err)
	}
	if status := h.readHoldState(id); status != "canceled/expired" {
		t.Fatalf("hold is %s after expiry, want canceled/expired", status)
	}
	if posted, onHold, _ := h.readBalance(h.payer); posted != 1000 || onHold != 0 {
		t.Fatalf("payer after expiry: %d posted, %d on hold", posted, onHold)
	}
	expectEvents(t, h.listOutbox(id),
		ledgerpg.HoldCreatedV1+" "+ledgerpg.HoldTopicV1+" v1",
		ledgerpg.HoldExpiredV1+" "+ledgerpg.HoldTopicV1+" v2")

	if err := runner.ExpireTenant(context.Background(), h.tenant); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if got := h.listOutbox(id); len(got) != 2 {
		t.Fatalf("second run published again: %v", got)
	}
}

func TestExpirySkipsAHoldLockedByACommitInFlight(t *testing.T) {
	h := newHoldAPI(t)
	id, deadline := h.placeShortHold(200 * time.Millisecond)
	time.Sleep(time.Until(deadline) + 50*time.Millisecond)
	pool, err := pgxpool.New(context.Background(), shared.appURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	expire := command.NewExpireHolds(bootstrap.NewPostingStore(postgres.NewDB(pool, postgres.WithSchema(productSchema, "ledger", "catalog"))), clock.System())
	ctx := tenancy.WithTenant(context.Background(), h.tenant)

	inFlight := beginScoped(t, connect(t, shared.appURL), productSchema, h.tenant.ID.String())
	if _, err = inFlight.Exec(context.Background(), `SELECT id FROM holds WHERE id = $1 FOR UPDATE`, id); err != nil {
		t.Fatal(err)
	}
	out, err := expire.Execute(ctx, command.ExpireHoldsInput{Limit: 10})
	if err != nil {
		t.Fatalf("expire while locked: %v", err)
	}
	for _, hold := range out.Expired {
		if hold.ID.String() == id {
			t.Fatal("expired a hold another transaction holds")
		}
	}
	if out.Overdue <= 0 {
		t.Fatalf("overdue %s while the hold waits, want positive", out.Overdue)
	}
	if err = inFlight.Rollback(context.Background()); err != nil {
		t.Fatal(err)
	}

	out, err = expire.Execute(ctx, command.ExpireHoldsInput{Limit: 10})
	if err != nil {
		t.Fatalf("expire after unlock: %v", err)
	}
	if len(out.Expired) != 1 || out.Expired[0].ID.String() != id || out.Overdue != 0 {
		t.Fatalf("after unlock expired %+v with overdue %s", out.Expired, out.Overdue)
	}
}

type fixedTenants []tenancy.Tenant

func (f fixedTenants) ListTenants() []tenancy.Tenant { return f }

func TestHoldOfASuspendedTenantStillExpiresAndGivesTheBalanceBack(t *testing.T) {
	h := newHoldAPI(t)
	runner := newExpiryRunner(t)
	id, deadline := h.placeShortHold(300 * time.Millisecond)
	suspendTenant(t, h.tenant)
	time.Sleep(time.Until(deadline) + 50*time.Millisecond)

	if err := runner.ExpireTenant(context.Background(), h.tenant); err != nil {
		t.Fatal(err)
	}

	if state := h.readHoldState(id); state != "canceled/expired" {
		t.Fatalf("hold is %s, want canceled/expired", state)
	}
	if posted, onHold, _ := h.readBalance(h.payer); posted != 1000 || onHold != 0 {
		t.Fatalf("payer after expiry: %d posted, %d on hold", posted, onHold)
	}
}

func TestHoldsWorkerExpiresAHoldWithinOneInterval(t *testing.T) {
	const interval = 200 * time.Millisecond
	h := newHoldAPI(t)
	pool, err := pgxpool.New(context.Background(), shared.appURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	worker, err := bootstrap.NewHoldExpiryWorker(postgres.NewDB(pool, postgres.WithSchema(productSchema, "ledger", "catalog")), fixedTenants{h.tenant},
		bootstrap.HoldExpiryOptions{Scan: time.Hour, Interval: interval, Batch: 100, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- worker.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})

	id, deadline := h.placeShortHold(500 * time.Millisecond)
	for h.readHoldState(id) == string(domain.HoldStatusPending) {
		if time.Since(deadline) > 2*interval+time.Second {
			t.Fatalf("hold still pending %s after its deadline", time.Since(deadline))
		}
		time.Sleep(20 * time.Millisecond)
	}
	late := time.Since(deadline)
	t.Logf("expired %s after its deadline (interval %s)", late.Round(time.Millisecond), interval)
	if state := h.readHoldState(id); state != "canceled/expired" {
		t.Fatalf("hold is %s, want canceled/expired", state)
	}
	if posted, onHold, _ := h.readBalance(h.payer); posted != 1000 || onHold != 0 {
		t.Fatalf("payer after expiry: %d posted, %d on hold", posted, onHold)
	}
}
