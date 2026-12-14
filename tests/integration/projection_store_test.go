//go:build integration

package integration

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kumi-labs/kumi-core/go/errs"
	"github.com/kumi-labs/kumi-core/go/ids"
	"github.com/kumi-labs/kumi-store/go/postgres"
	"github.com/kumi-labs/kumi-tenancy/go/tenancy"

	projectionpg "github.com/kumi-labs/core-kura/internal/projection/adapters/postgres"
	"github.com/kumi-labs/core-kura/internal/projection/domain"
)

func newProjectionStore(t *testing.T) (*projectionpg.Store, context.Context) {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), shared.appURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	ctx := tenancy.WithTenant(context.Background(), sharedTenants.ListTenants()[1])
	return projectionpg.NewStore(postgres.NewDB(pool, postgres.WithSchemaSuffixes("read"))), ctx
}

func buildPostingChange(ref domain.BalanceRef, version, posted int64, at time.Time) domain.BalanceChange {
	return domain.BalanceChange{BalanceRef: ref, Version: version, SourceID: ids.NewV7(), PostedAfter: &posted, ChangedAt: at}
}

func readBalance(ctx context.Context, t *testing.T, store *projectionpg.Store, ref domain.BalanceRef) domain.Balance {
	t.Helper()
	balance, err := store.GetBalance(ctx, ref, nil)
	if err != nil {
		t.Fatal(err)
	}
	return balance
}

func TestBalanceVersionWaitsForTheMissingChange(t *testing.T) {
	store, ctx := newProjectionStore(t)
	ref := domain.BalanceRef{AccountID: ids.NewV7(), Asset: "BRL", BalanceKey: "default"}
	start := time.Now().UTC()

	if err := store.ApplyBalanceChanges(ctx, []domain.BalanceChange{buildPostingChange(ref, 2, 300, start.Add(time.Second))}); err != nil {
		t.Fatal(err)
	}
	if got := readBalance(ctx, t, store, ref); got.Version != 0 {
		t.Fatalf("version 2 without version 1 must not be visible, got %+v", got)
	}
	if err := store.ApplyBalanceChanges(ctx, []domain.BalanceChange{buildPostingChange(ref, 1, 100, start)}); err != nil {
		t.Fatal(err)
	}
	if got := readBalance(ctx, t, store, ref); got.Version != 2 || got.Posted != 300 {
		t.Fatalf("want version 2 posted 300 once the gap is filled, got %+v", got)
	}
}

func TestHoldCommitMovesPostedAndOnHoldInOneVersion(t *testing.T) {
	store, ctx := newProjectionStore(t)
	ref := domain.BalanceRef{AccountID: ids.NewV7(), Asset: "BRL", BalanceKey: "default"}
	start := time.Now().UTC()
	holdID := ids.NewV7()
	changes := []domain.BalanceChange{
		buildPostingChange(ref, 1, 1000, start),
		{BalanceRef: ref, Version: 2, SourceID: holdID, OnHoldDelta: 300, ChangedAt: start.Add(time.Second)},
		{BalanceRef: ref, Version: 3, SourceID: holdID, OnHoldDelta: -300, ChangedAt: start.Add(2 * time.Second)},
		buildPostingChange(ref, 3, 750, start.Add(2*time.Second)),
	}
	for _, change := range []domain.BalanceChange{changes[2], changes[0], changes[3], changes[1]} {
		if err := store.ApplyBalanceChanges(ctx, []domain.BalanceChange{change}); err != nil {
			t.Fatal(err)
		}
	}
	if got := readBalance(ctx, t, store, ref); got.Version != 3 || got.Posted != 750 || got.OnHold != 0 {
		t.Fatalf("want version 3 posted 750 on_hold 0, got %+v", got)
	}
	held, err := store.GetBalance(ctx, ref, new(start.Add(time.Second)))
	if err != nil {
		t.Fatal(err)
	}
	if held.Version != 2 || held.Posted != 1000 || held.OnHold != 300 || held.Available() != 700 {
		t.Fatalf("want the held balance at version 2, got %+v", held)
	}
	if _, err := store.GetBalance(ctx, ref, new(start.Add(-time.Second))); !errs.HasCode(err, errs.NotFound) {
		t.Fatalf("want not found before the first change, got %v", err)
	}
}

func TestInboxAppliesAnEventOnce(t *testing.T) {
	store, ctx := newProjectionStore(t)
	eventID := ids.NewV7()
	applied := 0
	for range 2 {
		if _, err := store.ProcessOnce(ctx, "projection-test", eventID, func(context.Context) error {
			applied++
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if applied != 1 {
		t.Fatalf("effect ran %d times", applied)
	}
	failing := ids.NewV7()
	if _, err := store.ProcessOnce(ctx, "projection-test", failing, func(context.Context) error {
		return errs.New(errs.Internal, "boom")
	}); err == nil {
		t.Fatal("want the effect error")
	}
	duplicate, err := store.ProcessOnce(ctx, "projection-test", failing, func(context.Context) error { return nil })
	if err != nil || duplicate {
		t.Fatalf("a failed effect must not be recorded: duplicate=%v err=%v", duplicate, err)
	}
}
