// Package eventactor names who caused each fact Kura writes to the outbox (ADR 23): the caller of the verified token
// in a request, else the worker job that runs it.
package eventactor

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
)

const (
	Product       = "kura"
	JobHoldExpiry = "kura-hold-expiry"
	JobScheduler  = "kura-scheduler"
	JobDailyClose = "kura-daily-close"
)

type jobKey struct{}

// WithJob makes the facts written under ctx without a token carry job as their system actor.
func WithJob(ctx context.Context, job string) context.Context {
	return context.WithValue(ctx, jobKey{}, job)
}

// BuildHeaders answers the outbox headers of a fact: the trace of ctx and its actor.
func BuildHeaders(ctx context.Context) (map[string]string, error) {
	return cloudevent.BuildHeaders(ctx, auth.BuildEventActor(ctx, readJob(ctx)))
}

func readJob(ctx context.Context) string {
	if job, ok := ctx.Value(jobKey{}).(string); ok && job != "" {
		return job
	}
	return Product
}
