package projector

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/kumi-labs/kumi-core/go/clock"
	"github.com/kumi-labs/kumi-core/go/ids"
	"github.com/kumi-labs/kumi-events/go/cloudevent"

	"github.com/kumi-labs/core-kura/internal/projection/domain"
)

type fakeProjector struct {
	transactions []domain.Transaction
	holds        []domain.Hold
	entries      []domain.StatementEntry
	changes      []domain.BalanceChange
	limits       []domain.OverdraftLimit
	snapshots    []domain.Snapshot
}

func (f *fakeProjector) SaveLedger(_ context.Context, l domain.Ledger) error {
	f.snapshots = append(f.snapshots, l.Snapshot)
	return nil
}

func (f *fakeProjector) SaveAsset(_ context.Context, a domain.Asset) error {
	f.snapshots = append(f.snapshots, a.Snapshot)
	return nil
}

func (f *fakeProjector) SaveAccount(_ context.Context, a domain.Account) error {
	f.snapshots = append(f.snapshots, a.Snapshot)
	return nil
}

func (f *fakeProjector) SaveRoute(_ context.Context, r domain.Route) error {
	f.snapshots = append(f.snapshots, r.Snapshot)
	return nil
}

func (f *fakeProjector) SaveFeePackage(_ context.Context, p domain.FeePackage) error {
	f.snapshots = append(f.snapshots, p.Snapshot)
	return nil
}

func (f *fakeProjector) SaveHolder(_ context.Context, h domain.Holder) error {
	f.snapshots = append(f.snapshots, h.Snapshot)
	return nil
}

func (f *fakeProjector) SaveTransaction(_ context.Context, t domain.Transaction) error {
	f.transactions = append(f.transactions, t)
	return nil
}

func (f *fakeProjector) SaveHold(_ context.Context, h domain.Hold) error {
	f.holds = append(f.holds, h)
	return nil
}

func (f *fakeProjector) AddStatementEntries(_ context.Context, e []domain.StatementEntry) error {
	f.entries = append(f.entries, e...)
	return nil
}

func (f *fakeProjector) ApplyBalanceChanges(_ context.Context, c []domain.BalanceChange) error {
	f.changes = append(f.changes, c...)
	return nil
}

func (f *fakeProjector) SetOverdraftLimit(_ context.Context, l domain.OverdraftLimit) error {
	f.limits = append(f.limits, l)
	return nil
}

func newTestProjector(t *testing.T) (*Projector, *fakeProjector) {
	t.Helper()
	store := &fakeProjector{}
	p, err := New(store, clock.NewFake(time.Date(2026, 12, 13, 19, 0, 0, 0, time.UTC)), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return p, store
}

func TestHandleEventRoutesByAggregate(t *testing.T) {
	p, store := newTestProjector(t)
	ctx := context.Background()
	events := []cloudevent.Event{
		{ID: ids.NewV7(), AggregateType: "transaction", Time: time.Now(), Data: []byte(`{"id":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d05","version":1,"created_at":"2026-12-13T18:55:54Z","entries":[
			{"id":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d06","account_id":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d03","kind":"principal","direction":"credit","amount":"5","asset":"BRL","balance_key":"default","balance_before":"0","balance_after":"5","version":1}]}`)},
		{ID: ids.NewV7(), AggregateType: "hold", Data: []byte(`{"id":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d0b","account_id":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d03","amount":"2","asset":"BRL","balance_key":"default","status":"pending","version":1,"balance_version":2,"created_at":"2026-12-13T18:56:00Z"}`)},
		{ID: ids.NewV7(), AggregateType: "balance_key", AggregateVersion: 3, Data: []byte(`{"account_id":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d03","asset":"BRL","balance_key":"default"}`)},
		{ID: ids.NewV7(), AggregateType: "partition", Data: []byte(`not read`)},
	}
	for _, event := range events {
		if err := p.HandleEvent(ctx, event); err != nil {
			t.Fatalf("%s: %v", event.AggregateType, err)
		}
	}
	if len(store.transactions) != 1 || len(store.holds) != 1 || len(store.entries) != 1 || len(store.changes) != 2 || len(store.limits) != 1 {
		t.Fatalf("store = %+v", store)
	}
	if store.changes[1].OnHoldDelta != 2 || store.limits[0].Version != 3 {
		t.Errorf("hold change %+v, limit %+v", store.changes[1], store.limits[0])
	}
}

func TestHandleEventMarksUnreadablePayloads(t *testing.T) {
	p, _ := newTestProjector(t)
	for _, aggregate := range []string{"transaction", "hold", "balance_key", "ledger", "asset", "account", "route", "fee_package", "holder"} {
		err := p.HandleEvent(context.Background(), cloudevent.Event{ID: ids.NewV7(), AggregateType: aggregate, Data: []byte(`{`)})
		if !errors.Is(err, ErrInvalidEvent) {
			t.Errorf("%s: want ErrInvalidEvent, got %v", aggregate, err)
		}
	}
}

func TestHandleEventSavesOnlyTheHeaderOfAReversedTransaction(t *testing.T) {
	p, store := newTestProjector(t)
	err := p.HandleEvent(context.Background(), cloudevent.Event{ID: ids.NewV7(), AggregateType: "transaction", Type: "kura.transaction.reversed.v1", Time: time.Now(),
		Data: []byte(`{"id":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d05","version":2,"reversed_by":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d08","created_at":"2026-12-13T18:55:54Z","entries":[
			{"id":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d06","account_id":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d03","kind":"principal","direction":"credit","amount":"5","asset":"BRL","balance_key":"default","balance_before":"0","balance_after":"5","version":1}]}`)})
	if err != nil {
		t.Fatal(err)
	}
	if len(store.transactions) != 1 || store.transactions[0].Version != 2 || len(store.entries) != 0 || len(store.changes) != 0 {
		t.Fatalf("store = %+v", store)
	}
}

func TestHandleEventKeepsNotedTransactionsOutOfStatementAndBalances(t *testing.T) {
	p, store := newTestProjector(t)
	err := p.HandleEvent(context.Background(), cloudevent.Event{ID: ids.NewV7(), AggregateType: "transaction", Type: "kura.transaction.created.v1", Time: time.Now(),
		Data: []byte(`{"id":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d05","type":"noted","version":1,"created_at":"2026-12-13T18:55:54Z","entries":[
			{"id":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d06","account_id":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d03","kind":"principal","direction":"credit","amount":"5","asset":"BRL","balance_key":"default"}]}`)})
	if err != nil {
		t.Fatal(err)
	}
	if len(store.transactions) != 1 || len(store.entries) != 0 || len(store.changes) != 0 {
		t.Fatalf("store = %+v", store)
	}
}

func TestHandleEventStoresCatalogSnapshots(t *testing.T) {
	p, store := newTestProjector(t)
	const id, ledger = "01937e1a-7b20-7c10-8a5e-1f6a2b3c4d01", "01937e1a-7b20-7c10-8a5e-1f6a2b3c4d02"
	payloads := map[string]string{
		"ledger":      `{"id":"` + id + `","name":"main","version":1}`,
		"asset":       `{"id":"` + id + `","code":"BRL","version":1}`,
		"account":     `{"id":"` + id + `","ledger_id":"` + ledger + `","alias":"@a","version":2}`,
		"route":       `{"id":"` + id + `","ledger_id":"` + ledger + `","code":"pix.out","version":3}`,
		"fee_package": `{"id":"` + id + `","ledger_id":"` + ledger + `","route_code":"pix.out","version":1}`,
		"holder":      `{"id":"` + id + `","type":"individual","status":"active","version":1}`,
	}
	for aggregate, payload := range payloads {
		if err := p.HandleEvent(context.Background(), cloudevent.Event{ID: ids.NewV7(), AggregateType: aggregate, Time: time.Now(), Data: []byte(payload)}); err != nil {
			t.Fatalf("%s: %v", aggregate, err)
		}
	}
	if len(store.snapshots) != len(payloads) {
		t.Fatalf("snapshots = %+v", store.snapshots)
	}
}
