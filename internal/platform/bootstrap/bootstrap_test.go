package bootstrap

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-runtime/go/app"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
)

func TestNewProducerNeedsBrokers(t *testing.T) {
	if _, err := newProducer(Config{}); err == nil {
		t.Error("want error without KAFKA_BROKERS")
	}
}

func TestCheckHealthFollowsReadiness(t *testing.T) {
	status := http.StatusOK
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/readyz" {
			t.Errorf("path = %s", r.URL.Path)
		}
		w.WriteHeader(status)
	}))
	defer server.Close()
	t.Setenv("ADMIN_ADDR", strings.TrimPrefix(server.URL, "http://"))

	if err := CheckHealth(context.Background()); err != nil {
		t.Fatalf("ready: %v", err)
	}
	status = http.StatusServiceUnavailable
	if err := CheckHealth(context.Background()); err == nil {
		t.Error("want error when not ready")
	}
}

func TestJobsDatabaseNeedsARoleOfItsOwn(t *testing.T) {
	a, err := app.New(context.Background(), app.Options{ServiceName: "test"})
	if err != nil {
		t.Fatal(err)
	}
	for name, cfg := range map[string]Config{
		"missing":        {},
		"the api's role": {JobsDatabaseURL: "postgres://kura_app@db/kura", Database: postgres.Config{URL: "postgres://kura_app@db/kura"}},
	} {
		var dbs databases
		if err := dbs.openJobs(context.Background(), a, cfg); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}
