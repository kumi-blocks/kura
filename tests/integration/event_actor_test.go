//go:build integration

package integration

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/kumi-blocks/libs/kumi-testkit/go/authtest"

	"github.com/kumi-blocks/kura/internal/apitypes"
	ledgerpg "github.com/kumi-blocks/kura/internal/ledger/adapters/postgres"
	"github.com/kumi-blocks/kura/internal/platform/eventactor"
)

const billingApp = "billing-app"

func readOutboxActor(t *testing.T, tenant tenancy.Tenant, aggregateID, eventType string) cloudevent.Actor {
	t.Helper()
	tx := beginScoped(t, connect(t, shared.appURL), productSchema, tenant.ID.String())
	var actor cloudevent.Actor
	err := tx.QueryRow(context.Background(),
		`SELECT coalesce(headers->>$3, ''), coalesce(headers->>$4, '') FROM outbox WHERE aggregate_id = $1 AND event_type = $2`,
		aggregateID, eventType, cloudevent.HeaderActorID, cloudevent.HeaderActorType).Scan(&actor.ID, &actor.Type)
	if err != nil {
		t.Fatalf("outbox row %s of %s: %v", eventType, aggregateID, err)
	}
	return actor
}

func (a *transactionAPI) postAsApp(legs ...string) *httptest.ResponseRecorder {
	a.t.Helper()
	body := `{"ledger_id":"` + a.ledgerID.String() + `","description":"Transfer","legs":[` + strings.Join(legs, ",") + `]}`
	req := httptest.NewRequest(http.MethodPost, "/kura/v1/transactions", strings.NewReader(body))
	req.Header.Set("Idempotency-Key", ids.NewV7().String())
	raw := authtest.Default().SignToken(authtest.Token{
		TenantID: a.tenant.ID, Scopes: listScopes(), Subject: billingApp, ClientID: billingApp,
		ProofKeyThumbprint: authtest.DefaultProofKey().ToThumbprint(),
	})
	req.Header.Set("Authorization", "DPoP "+raw)
	req.Header.Set("DPoP", authtest.DefaultProofKey().SignProof(req, raw))
	rec := httptest.NewRecorder()
	a.router.ServeHTTP(rec, req)
	return rec
}

func TestATransactionOfAnAppTokenCarriesTheApp(t *testing.T) {
	api := newTransactionAPI(t)
	funding, payer := api.openAccount("active", true), api.openAccount("active", false)
	rec := api.postAsApp(buildLegJSON(funding, "debit", "100"), buildLegJSON(payer, "credit", "100"))
	if rec.Code != http.StatusCreated {
		t.Fatalf("post: %d %s", rec.Code, rec.Body.String())
	}
	created := decodeBody[apitypes.Transaction](t, rec)
	want := cloudevent.Actor{ID: billingApp, Type: cloudevent.ActorApp}
	if got := readOutboxActor(t, api.tenant, created.Id.String(), ledgerpg.TransactionCreatedV1); got != want {
		t.Fatalf("actor %+v, want %+v", got, want)
	}
}

func TestAHolderOfAUserTokenCarriesTheUser(t *testing.T) {
	api := newCatalogAPI(t)
	holder := api.createHolder(generateCPF(), apitypes.Individual, "Maria")
	actor := readOutboxActor(t, api.tenant, holder.Id.String(), "kura.holder.created.v1")
	if want := (cloudevent.Actor{ID: "authtest-user", Type: cloudevent.ActorUser}); actor != want {
		t.Fatalf("actor %+v, want %+v", actor, want)
	}
}

func TestAnExpiredHoldCarriesTheExpiryJob(t *testing.T) {
	h := newHoldAPI(t)
	runner := newExpiryRunner(t)
	id, deadline := h.placeShortHold(200 * time.Millisecond)
	time.Sleep(time.Until(deadline) + 50*time.Millisecond)
	if err := runner.ExpireTenant(context.Background(), h.tenant); err != nil {
		t.Fatal(err)
	}
	if got := readOutboxActor(t, h.tenant, id, ledgerpg.HoldCreatedV1); got.Type != cloudevent.ActorUser {
		t.Fatalf("created by %+v, want the user of the token", got)
	}
	want := cloudevent.Actor{ID: eventactor.JobHoldExpiry, Type: cloudevent.ActorSystem}
	if got := readOutboxActor(t, h.tenant, id, ledgerpg.HoldExpiredV1); got != want {
		t.Fatalf("expired by %+v, want %+v", got, want)
	}
}
