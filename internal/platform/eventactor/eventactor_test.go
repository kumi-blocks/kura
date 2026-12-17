package eventactor_test

import (
	"context"
	"testing"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"

	"github.com/kumi-blocks/kura/internal/platform/eventactor"
)

func readActor(ctx context.Context, t *testing.T) cloudevent.Actor {
	t.Helper()
	headers, err := eventactor.BuildHeaders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return cloudevent.Actor{ID: headers[cloudevent.HeaderActorID], Type: headers[cloudevent.HeaderActorType]}
}

func TestTheTokenNamesTheActorEvenInsideAJob(t *testing.T) {
	ctx := auth.WithClaims(eventactor.WithJob(context.Background(), eventactor.JobScheduler), auth.Claims{Subject: "user-1", ClientID: "console"})
	if got := readActor(ctx, t); got != (cloudevent.Actor{ID: "user-1", Type: cloudevent.ActorUser}) {
		t.Fatalf("actor %+v", got)
	}
}

func TestWithoutATokenTheJobIsTheActor(t *testing.T) {
	cases := map[string]struct {
		ctx  context.Context
		want string
	}{
		"job":    {eventactor.WithJob(context.Background(), eventactor.JobDailyClose), eventactor.JobDailyClose},
		"no job": {context.Background(), eventactor.Product},
	}
	for name, tc := range cases {
		if got := readActor(tc.ctx, t); got != (cloudevent.Actor{ID: tc.want, Type: cloudevent.ActorSystem}) {
			t.Errorf("%s: actor %+v", name, got)
		}
	}
}
