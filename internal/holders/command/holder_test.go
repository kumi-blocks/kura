package command

import (
	"context"
	"testing"

	"github.com/kumi-labs/kumi-core/go/clock"
	"github.com/kumi-labs/kumi-core/go/ids"
	"github.com/kumi-labs/kumi-core/go/page"

	"github.com/kumi-labs/core-kura/internal/holders/domain"
)

type fakeHolders struct {
	holder  domain.Holder
	events  []domain.HolderEvent
	updates int
}

func (f *fakeHolders) RunInTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}

func (f *fakeHolders) RecordEvent(_ context.Context, event domain.HolderEvent) error {
	f.events = append(f.events, event)
	return nil
}

func (f *fakeHolders) CreateHolder(_ context.Context, holder domain.Holder) (domain.Holder, error) {
	holder.Version = 1
	f.holder = holder
	return holder, nil
}

func (f *fakeHolders) GetHolder(context.Context, ids.UUID) (domain.Holder, error) {
	return f.holder, nil
}

func (f *fakeHolders) LockHolder(context.Context, ids.UUID) (domain.Holder, error) {
	return f.holder, nil
}

func (f *fakeHolders) ListHolders(context.Context, domain.HolderFilter, page.Request) ([]domain.Holder, error) {
	return []domain.Holder{f.holder}, nil
}

func (f *fakeHolders) UpdateHolder(_ context.Context, holder domain.Holder) (domain.Holder, error) {
	f.updates++
	holder.Version++
	f.holder = holder
	return holder, nil
}

func TestCreateHolderStartsActiveAndRecordsTheEvent(t *testing.T) {
	f := &fakeHolders{}
	document, err := domain.ParseDocument("529.982.247-25", domain.HolderTypeIndividual)
	if err != nil {
		t.Fatal(err)
	}
	created, err := NewCreateHolder(f, f, f, ids.NewGenerator(clock.System())).Execute(context.Background(), CreateHolderInput{
		Document: document, Type: domain.HolderTypeIndividual, Name: "Maria",
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.Status != domain.HolderStatusActive || created.ID.IsNil() || created.Document.Number() != "52998224725" {
		t.Fatalf("created = %+v", created)
	}
	if len(f.events) != 1 || f.events[0].Verb != "created" || f.events[0].Version != 1 || f.events[0].AggregateID != created.ID.String() {
		t.Fatalf("events = %+v", f.events)
	}
}

func TestUpdateHolderRecordsAnEventOnlyWhenSomethingChanged(t *testing.T) {
	f := &fakeHolders{holder: domain.Holder{ID: ids.NewV7(), Name: "Maria", Status: domain.HolderStatusActive, Version: 1}}
	update := NewUpdateHolder(f, f, f)
	same := "Maria"
	unchanged, err := update.Execute(context.Background(), UpdateHolderInput{HolderID: f.holder.ID, Changes: domain.HolderChanges{Name: &same}})
	if err != nil || unchanged.Version != 1 || f.updates != 0 || len(f.events) != 0 {
		t.Fatalf("unchanged = %+v, updates = %d, events = %d, err = %v", unchanged, f.updates, len(f.events), err)
	}
	inactive := domain.HolderStatusInactive
	updated, err := update.Execute(context.Background(), UpdateHolderInput{HolderID: f.holder.ID, Changes: domain.HolderChanges{Status: &inactive}})
	if err != nil || updated.Status != inactive || updated.Version != 2 {
		t.Fatalf("updated = %+v, err = %v", updated, err)
	}
	if len(f.events) != 1 || f.events[0].Verb != "updated" || f.events[0].Version != 2 {
		t.Fatalf("events = %+v", f.events)
	}
}
