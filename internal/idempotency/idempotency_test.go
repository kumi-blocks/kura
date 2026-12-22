package idempotency_test

import (
	"context"
	"errors"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"

	"github.com/kumi-blocks/kura/internal/errcodes"
	"github.com/kumi-blocks/kura/internal/idempotency"
)

type memoryStore struct {
	answers map[string]idempotency.StoredResponse
	saveErr error
}

func newMemoryStore() *memoryStore {
	return &memoryStore{answers: map[string]idempotency.StoredResponse{}}
}

func (m *memoryStore) RunWithKeeper(ctx context.Context, fn func(ctx context.Context, keeper idempotency.Keeper) error) error {
	return fn(ctx, m)
}

func (m *memoryStore) ClaimIdempotencyKey(_ context.Context, key idempotency.Key) (*idempotency.StoredResponse, error) {
	if stored, ok := m.answers[key.Operation+key.Key]; ok {
		return &stored, nil
	}
	return nil, nil
}

func (m *memoryStore) SaveIdempotencyResponse(_ context.Context, key idempotency.Key, response idempotency.StoredResponse) error {
	if m.saveErr != nil {
		return m.saveErr
	}
	m.answers[key.Operation+key.Key] = response
	return nil
}

func (m *memoryStore) RunInSavepoint(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}

type createInput struct{ Name string }

type created struct{ Number int }

type creator struct {
	calls int
	err   error
}

func (c *creator) create(context.Context, createInput) (created, error) {
	c.calls++
	if c.err != nil {
		return created{}, c.err
	}
	return created{Number: c.calls}, nil
}

func newCreateCommand(store idempotency.Store, c *creator, operation string) *idempotency.Command[createInput, created] {
	return idempotency.NewCommand(store, idempotency.Operation{Name: operation, HashVersion: "test.v1\n", Status: 201}, c.create)
}

func TestSameKeyAndBodyRunTheWriteOnceAndAnswerTheFirstResult(t *testing.T) {
	c := &creator{}
	cmd := newCreateCommand(newMemoryStore(), c, "POST /things")
	first, replayed, err := cmd.Execute(context.Background(), "k1", createInput{Name: "a"})
	if err != nil || replayed || first.Number != 1 {
		t.Fatalf("first = %+v, replayed %v, %v", first, replayed, err)
	}
	again, replayed, err := cmd.Execute(context.Background(), "k1", createInput{Name: "a"})
	if err != nil || !replayed || again != first || c.calls != 1 {
		t.Fatalf("again = %+v, replayed %v, %d calls, %v", again, replayed, c.calls, err)
	}
}

func TestSameKeyWithAnotherBodyIsRefusedAndRunsNothing(t *testing.T) {
	c := &creator{}
	cmd := newCreateCommand(newMemoryStore(), c, "POST /things")
	if _, _, err := cmd.Execute(context.Background(), "k1", createInput{Name: "a"}); err != nil {
		t.Fatal(err)
	}
	_, replayed, err := cmd.Execute(context.Background(), "k1", createInput{Name: "b"})
	if !errs.HasCode(err, errs.IdempotencyKeyReused) || replayed || c.calls != 1 {
		t.Fatalf("replayed %v, %d calls, %v", replayed, c.calls, err)
	}
}

func TestAKeyBelongsToOneOperation(t *testing.T) {
	store, c := newMemoryStore(), &creator{}
	for _, operation := range []string{"POST /things", "POST /others"} {
		if _, replayed, err := newCreateCommand(store, c, operation).Execute(context.Background(), "k1", createInput{Name: "a"}); err != nil || replayed {
			t.Fatalf("%s: replayed %v, %v", operation, replayed, err)
		}
	}
}

func TestWithoutAKeyEveryRequestRunsAndNothingIsKept(t *testing.T) {
	store, c := newMemoryStore(), &creator{}
	cmd := newCreateCommand(store, c, "POST /things")
	for range 2 {
		if _, replayed, err := cmd.Execute(context.Background(), "", createInput{Name: "a"}); err != nil || replayed {
			t.Fatalf("replayed %v, %v", replayed, err)
		}
	}
	if c.calls != 2 || len(store.answers) != 0 {
		t.Fatalf("%d calls, %d answers kept", c.calls, len(store.answers))
	}
}

func TestOnlyRefusalsThatStayTrueAreKept(t *testing.T) {
	cases := map[string]struct {
		err  error
		kept bool
	}{
		"already exists": {errs.New(errcodes.AlreadyExists, "name taken"), true},
		"not found":      {errs.New(errs.NotFound, ""), true},
		"conflict":       {errs.New(errs.Conflict, ""), false},
		"in progress":    {errs.New(errs.IdempotencyInProgress, ""), false},
		"internal":       {errs.New(errs.Internal, ""), false},
		"plain error":    {errors.New("connection lost"), false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c := &creator{err: tc.err}
			cmd := newCreateCommand(newMemoryStore(), c, "POST /things")
			if _, replayed, err := cmd.Execute(context.Background(), "k1", createInput{}); !errors.Is(err, tc.err) || replayed {
				t.Fatalf("first: replayed %v, %v", replayed, err)
			}
			c.err = nil
			_, replayed, err := cmd.Execute(context.Background(), "k1", createInput{})
			if replayed != tc.kept || (err != nil) != tc.kept {
				t.Fatalf("again: replayed %v, %v, want kept %v", replayed, err, tc.kept)
			}
			if tc.kept && err.Error() != tc.err.Error() {
				t.Fatalf("replayed %v, want %v", err, tc.err)
			}
		})
	}
}

func TestAnAnswerThatCannotBeKeptFailsTheWrite(t *testing.T) {
	store := newMemoryStore()
	store.saveErr = errors.New("connection lost")
	if _, _, err := newCreateCommand(store, &creator{}, "POST /things").Execute(context.Background(), "k1", createInput{}); !errors.Is(err, store.saveErr) {
		t.Fatalf("err = %v, want the write to fail with the answer", err)
	}
}
