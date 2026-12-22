package command

import (
	"context"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/holders/domain"
	"github.com/kumi-blocks/kura/internal/idempotency"
)

type fakeKeeper struct {
	answers map[string]idempotency.StoredResponse
}

func (f *fakeKeeper) RunWithKeeper(ctx context.Context, fn func(ctx context.Context, keeper idempotency.Keeper) error) error {
	return fn(ctx, f)
}

func (f *fakeKeeper) ClaimIdempotencyKey(_ context.Context, key idempotency.Key) (*idempotency.StoredResponse, error) {
	if stored, ok := f.answers[key.Key]; ok {
		return &stored, nil
	}
	return nil, nil
}

func (f *fakeKeeper) SaveIdempotencyResponse(_ context.Context, key idempotency.Key, response idempotency.StoredResponse) error {
	f.answers[key.Key] = response
	return nil
}

func (f *fakeKeeper) RunInSavepoint(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}

func buildHolderInput(t *testing.T, number string) CreateHolderInput {
	t.Helper()
	document, err := domain.ParseDocument(number, domain.HolderTypeIndividual)
	if err != nil {
		t.Fatal(err)
	}
	return CreateHolderInput{Document: document, Type: domain.HolderTypeIndividual, Name: "Maria"}
}

func TestReplayOfAHolderKeepsNoPersonalDataAndAnswersTheHolderAsItIsNow(t *testing.T) {
	keeper, holders := &fakeKeeper{answers: map[string]idempotency.StoredResponse{}}, &fakeHolders{}
	create := NewIdempotentCreateHolder(keeper, holders, NewCreateHolder(holders, holders, holders, ids.NewGenerator(clock.System())))
	in := buildHolderInput(t, "529.982.247-25")
	first, replayed, err := create.Execute(context.Background(), "k1", in)
	if err != nil || replayed {
		t.Fatalf("replayed %v, %v", replayed, err)
	}
	if body := string(keeper.answers["k1"].Body); body != `"`+first.ID.String()+`"` || strings.Contains(body, "Maria") {
		t.Fatalf("kept answer = %s, want only the id", body)
	}

	holders.holder.Name = "Maria Silva"
	again, replayed, err := create.Execute(context.Background(), "k1", in)
	if err != nil || !replayed || again.ID != first.ID || again.Name != "Maria Silva" || len(holders.events) != 1 {
		t.Fatalf("again = %s, replayed %v, %d events, %v", again.ID, replayed, len(holders.events), err)
	}
}

func TestHoldersThatDifferOnlyInTheDocumentAreDifferentRequests(t *testing.T) {
	keeper, holders := &fakeKeeper{answers: map[string]idempotency.StoredResponse{}}, &fakeHolders{}
	create := NewIdempotentCreateHolder(keeper, holders, NewCreateHolder(holders, holders, holders, ids.NewGenerator(clock.System())))
	if _, _, err := create.Execute(context.Background(), "k1", buildHolderInput(t, "529.982.247-25")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := create.Execute(context.Background(), "k1", buildHolderInput(t, "111.444.777-35")); !errs.HasCode(err, errs.IdempotencyKeyReused) {
		t.Fatalf("err = %v, want KUMI-0008", err)
	}
}
