//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	ledgerrest "github.com/kumi-blocks/kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-testkit/go"

	"github.com/kumi-blocks/kura/internal/catalog/catalogapi"
	ledgerpg "github.com/kumi-blocks/kura/internal/ledger/adapters/postgres"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
)

func (h *holdAPI) reverse(transactionID fmt.Stringer, key, body string) *httptest.ResponseRecorder {
	h.t.Helper()
	return h.send("/ledger/v1/transactions/"+transactionID.String()+"/reversal", key, body)
}

func (h *holdAPI) transfer(from, to ids.UUID, amount string) ledgerrest.Transaction {
	h.t.Helper()
	rec := h.post(ids.NewV7().String(), buildLegJSON(from, "debit", amount), buildLegJSON(to, "credit", amount))
	if rec.Code != http.StatusCreated {
		h.t.Fatalf("transfer: %d %s", rec.Code, rec.Body.String())
	}
	return decodeBody[ledgerrest.Transaction](h.t, rec)
}

func (h *holdAPI) readReversalPayload(aggregateID string) ledgerrest.Transaction {
	h.t.Helper()
	tx := beginScoped(h.t, connect(h.t, shared.appURL), tenantSchemaB, h.tenant.ID.String())
	var payload []byte
	err := tx.QueryRow(context.Background(), `SELECT payload FROM outbox WHERE aggregate_id = $1 AND event_type = $2`, aggregateID, ledgerpg.TransactionReversedV1).
		Scan(&payload)
	if err != nil {
		h.t.Fatal(err)
	}
	var out ledgerrest.Transaction
	if err := json.Unmarshal(payload, &out); err != nil {
		h.t.Fatal(err)
	}
	return out
}

func TestReversalMirrorsTheOriginalAndLinksBoth(t *testing.T) {
	h := newHoldAPI(t)
	original := h.transfer(h.payer, h.payee, "250")
	key := ids.NewV7().String()

	first := h.reverse(original.Id, key, `{"description":"Customer refund","external_id":"refund-`+key+`"}`)
	if first.Code != http.StatusCreated {
		t.Fatalf("reverse: %d %s", first.Code, first.Body.String())
	}
	reversal := decodeBody[ledgerrest.Transaction](t, first)
	if reversal.Type != ledgerrest.Reversal || reversal.ReversalOf == nil || *reversal.ReversalOf != original.Id || reversal.Version != 1 {
		t.Fatalf("unexpected reversal: %+v", reversal)
	}
	assertMirroredEntries(t, original, reversal)
	if posted, _, version := h.readBalance(h.payer); posted != 1000 || version != 3 {
		t.Fatalf("payer is %d posted at version %d", posted, version)
	}
	if posted, _, _ := h.readBalance(h.payee); posted != 0 {
		t.Fatalf("payee has %d", posted)
	}

	replay := h.reverse(original.Id, key, `{"description":"Customer refund","external_id":"refund-`+key+`"}`)
	if replay.Code != http.StatusCreated || replay.Header().Get("Idempotent-Replayed") != "true" || replay.Body.String() != first.Body.String() {
		t.Fatalf("replay: %d %s", replay.Code, replay.Body.String())
	}
	h.expectProblem(h.reverse(original.Id, key, `{}`), errs.IdempotencyKeyReused)
	h.expectProblem(h.reverse(original.Id, "", `{}`), errs.IdempotencyKeyRequired)
	h.expectProblem(h.reverse(original.Id, ids.NewV7().String(), `{}`), domain.ErrTransactionAlreadyReversed)
	h.expectProblem(h.reverse(reversal.Id, ids.NewV7().String(), `{}`), domain.ErrTransactionNotReversible)
	h.expectProblem(h.reverse(ids.NewV7(), ids.NewV7().String(), `{}`), errs.NotFound)
	h.expectReversalEvents(original, reversal)
}

func assertMirroredEntries(t *testing.T, original, reversal ledgerrest.Transaction) {
	t.Helper()
	if len(reversal.Entries) != len(original.Entries) {
		t.Fatalf("reversal has %d entries, original %d", len(reversal.Entries), len(original.Entries))
	}
	for i, e := range reversal.Entries {
		o := original.Entries[i]
		if e.AccountId != o.AccountId || e.Amount != o.Amount || e.Direction == o.Direction || *e.Version != *o.Version+1 || *e.BalanceBefore != *o.BalanceAfter {
			t.Fatalf("entry %d %+v does not mirror %+v", i, e, o)
		}
	}
}

func (h *holdAPI) expectReversalEvents(original, reversal ledgerrest.Transaction) {
	h.t.Helper()
	expectEvents(h.t, h.listOutbox(reversal.Id.String()), ledgerpg.TransactionCreatedV1+" "+ledgerpg.TransactionTopicV1+" v1")
	expectEvents(h.t, h.listOutbox(original.Id.String()),
		ledgerpg.TransactionCreatedV1+" "+ledgerpg.TransactionTopicV1+" v1",
		ledgerpg.TransactionReversedV1+" "+ledgerpg.TransactionTopicV1+" v2")
	reversed := h.readReversalPayload(original.Id.String())
	if reversed.ReversedBy == nil || *reversed.ReversedBy != reversal.Id || reversed.Version != 2 || len(reversed.Entries) != len(original.Entries) {
		h.t.Fatalf("unexpected reversed payload: %+v", reversed)
	}
}

func TestReversalFollowsTheOverdraftRules(t *testing.T) {
	h := newHoldAPI(t)
	original := h.transfer(h.payer, h.payee, "400")
	h.transfer(h.payee, h.payer, "300")

	h.expectProblem(h.reverse(original.Id, ids.NewV7().String(), `{}`), domain.ErrInsufficientFunds)
	if posted, _, _ := h.readBalance(h.payee); posted != 100 {
		t.Fatalf("payee has %d after a refused reversal", posted)
	}
	small := h.transfer(h.payer, h.payee, "50")
	h.exec(`UPDATE accounts SET status = 'blocked' WHERE id = $1`, h.payee)
	h.expectProblem(h.reverse(small.Id, ids.NewV7().String(), `{}`), catalogapi.ErrAccountBlocked)
	h.exec(`UPDATE accounts SET status = 'active' WHERE id = $1`, h.payee)
	if rec := h.reverse(small.Id, ids.NewV7().String(), `{}`); rec.Code != http.StatusCreated {
		t.Fatalf("reverse: %d %s", rec.Code, rec.Body.String())
	}
}

func TestReversalOfACommittedHold(t *testing.T) {
	h := newHoldAPI(t)
	hold := h.placeHold("")
	rec := h.commitHold(hold.Id, ids.NewV7().String(), buildLegJSON(h.payer, "debit", "200"), buildLegJSON(h.payee, "credit", "200"))
	if rec.Code != http.StatusOK {
		t.Fatalf("commit: %d %s", rec.Code, rec.Body.String())
	}
	committed := decodeBody[ledgerrest.CommitHoldResult](t, rec)

	reversal := h.reverse(committed.Transaction.Id, ids.NewV7().String(), `{}`)
	if reversal.Code != http.StatusCreated {
		t.Fatalf("reverse: %d %s", reversal.Code, reversal.Body.String())
	}
	if posted, onHold, _ := h.readBalance(h.payer); posted != 1000 || onHold != 0 {
		t.Fatalf("payer is %d posted, %d on hold", posted, onHold)
	}
}

func TestConcurrentReversalsOfOneTransaction(t *testing.T) {
	h := newHoldAPI(t)
	original := h.transfer(h.payer, h.payee, "100")
	const attempts = 8
	codes := make([]int, attempts)
	var wg sync.WaitGroup
	for i := range attempts {
		wg.Go(func() {
			codes[i] = h.reverse(original.Id, ids.NewV7().String(), `{}`).Code
		})
	}
	wg.Wait()
	created := 0
	for _, code := range codes {
		switch code {
		case http.StatusCreated:
			created++
		case http.StatusConflict:
		default:
			t.Fatalf("unexpected status %d in %v", code, codes)
		}
	}
	if created != 1 {
		t.Fatalf("%d reversals were created, want 1: %v", created, codes)
	}
	if posted, _, _ := h.readBalance(h.payer); posted != 1000 {
		t.Fatalf("payer has %d", posted)
	}
}

func TestProjectionShowsTheReversalLink(t *testing.T) {
	client := newKuraClient(t, startKura(t))
	asset := "R" + strings.ToUpper(strings.ReplaceAll(ids.NewV7().String(), "-", "")[20:32])
	source, destination := client.createAccounts(asset)
	original := client.transfer(source.LedgerId, source, destination, asset, "700")

	var partial, reversal ledgerrest.Transaction
	client.expect(client.send(http.MethodPost, "/ledger/v1/transactions/"+original.Id.String()+"/reversal", map[string]any{
		"legs": []map[string]any{
			{"account_id": source.Id, "direction": "debit", "amount": "200", "asset": asset},
			{"account_id": destination.Id, "direction": "credit", "amount": "200", "asset": asset},
		},
	}), http.StatusCreated, &partial)
	client.expect(client.send(http.MethodPost, "/ledger/v1/transactions/"+original.Id.String()+"/reversal", map[string]any{"description": "refund"}), http.StatusCreated, &reversal)
	statementPath := "/ledger/v1/accounts/" + destination.Id.String() + "/statement?asset=" + asset
	testkit.WaitFor(t, "the projection of the reversal", func() bool {
		var got ledgerrest.Transaction
		response := client.send(http.MethodGet, "/ledger/v1/transactions/"+original.Id.String()+"?min_version=1", nil)
		if response.status != http.StatusOK || json.Unmarshal(response.body, &got) != nil {
			return false
		}
		return got.ReversedBy != nil && client.send(http.MethodGet, statementPath+"&min_version=3", nil).status == http.StatusOK
	})

	assertStatementLinks(t, client.readStatement(destination.Id, url.Values{"asset": {asset}}), original, partial, reversal)
	var balance ledgerrest.Balance
	client.expect(client.send(http.MethodGet, "/ledger/v1/accounts/"+destination.Id.String()+"/balances/"+asset+"?min_version=3", nil), http.StatusOK, &balance)
	if balance.Posted != "0" || balance.Version != 3 {
		t.Errorf("destination balance = %+v, want 0 at version 3", balance)
	}

	var got ledgerrest.Transaction
	client.expect(client.send(http.MethodGet, "/ledger/v1/transactions/"+original.Id.String(), nil), http.StatusOK, &got)
	if got.Version != 3 || got.ReversedBy == nil || *got.ReversedBy != reversal.Id || got.Reversals == nil || len(*got.Reversals) != 2 {
		t.Errorf("original transaction = %+v", got)
	}
}

func assertStatementLinks(t *testing.T, statement ledgerrest.StatementList, original, partial, reversal ledgerrest.Transaction) {
	t.Helper()
	if len(statement.Data) != 3 {
		t.Fatalf("statement = %+v", statement.Data)
	}
	newest, middle, oldest := statement.Data[0], statement.Data[1], statement.Data[2]
	if newest.TransactionId != reversal.Id || newest.ReversalOf == nil || *newest.ReversalOf != original.Id || newest.BalanceAfter != "0" {
		t.Errorf("reversal entry = %+v", newest)
	}
	if middle.TransactionId != partial.Id || middle.ReversalOf == nil || *middle.ReversalOf != original.Id || middle.Amount != "200" {
		t.Errorf("partial reversal entry = %+v", middle)
	}
	if oldest.TransactionId != original.Id || oldest.ReversedBy == nil || *oldest.ReversedBy != reversal.Id ||
		oldest.ReversedAmount == nil || *oldest.ReversedAmount != "700" {
		t.Errorf("original entry = %+v", oldest)
	}
}
