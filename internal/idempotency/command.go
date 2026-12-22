package idempotency

import "context"

// Operation names a write in the kept answers. HashVersion changes when the same request must stop matching the
// requests hashed before.
type Operation struct {
	Name        string
	HashVersion string
	Status      int
}

// Command is a use case that takes an optional Idempotency-Key: without one it runs every time it is called.
type Command[In, Out any] struct {
	store     Store
	operation Operation
	execute   func(ctx context.Context, in In) (Out, error)
}

// NewCommand needs an execute that joins the transaction store puts in its context. The JSON of In is the request
// that is compared and the JSON of Out is the answer that is kept, so a write of holder data cannot use it.
func NewCommand[In, Out any](store Store, operation Operation, execute func(ctx context.Context, in In) (Out, error)) *Command[In, Out] {
	return &Command[In, Out]{store: store, operation: operation, execute: execute}
}

func (c *Command[In, Out]) Execute(ctx context.Context, idempotencyKey string, in In) (Out, bool, error) {
	if idempotencyKey == "" {
		out, err := c.execute(ctx, in)
		return out, false, err
	}
	key, err := BuildKey(c.operation.Name, c.operation.HashVersion, idempotencyKey, in)
	if err != nil {
		var zero Out
		return zero, false, err
	}
	return RunOnce(ctx, c.store, key, c.operation.Status, func(ctx context.Context) (Out, error) { return c.execute(ctx, in) })
}
