package contract

import (
	"testing"
)

const transactionPayload = `{"id":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d05","ledger_id":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d01",
"type":"posting","description":"Pix out","version":1,"created_at":"2026-12-13T18:55:54.079Z","entries":[
{"id":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d06","account_id":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d03","kind":"principal","direction":"debit","amount":"50000","asset":"BRL","balance_key":"default","balance_before":"200150","balance_after":"150150","version":5},
{"id":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d07","account_id":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d04","kind":"principal","direction":"credit","amount":"50000","asset":"BRL","balance_key":"","balance_before":"0","balance_after":"50000","version":1}]}`

func TestParseTransactionEventBuildsEntriesAndChanges(t *testing.T) {
	event, err := ParseTransactionEvent([]byte(transactionPayload))
	if err != nil {
		t.Fatal(err)
	}
	if event.Transaction.Version != 1 || string(event.Transaction.Body) != transactionPayload {
		t.Errorf("transaction = %+v", event.Transaction)
	}
	if len(event.Entries) != 2 || len(event.Changes) != 2 {
		t.Fatalf("want 2 entries and 2 changes, got %d and %d", len(event.Entries), len(event.Changes))
	}
	first := event.Entries[0]
	want := first
	want.Amount, want.BalanceBefore, want.BalanceAfter, want.Description, want.Version = 50000, 200150, 150150, "Pix out", 5
	want.TransactionID = event.Transaction.ID
	if first != want {
		t.Errorf("entry = %+v, want %+v", first, want)
	}
	second := event.Changes[1]
	if second.BalanceKey != "default" || *second.PostedAfter != 50000 || second.Version != 1 || second.SourceID != event.Entries[1].EntryID {
		t.Errorf("change = %+v", second)
	}
}

func TestParseTransactionEventRejectsBadPayloads(t *testing.T) {
	for name, payload := range map[string]string{
		"not json":     `{`,
		"no id":        `{"version":1}`,
		"bad amount":   `{"id":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d05","version":1,"entries":[{"amount":"1.5","balance_before":"0","balance_after":"0","version":1}]}`,
		"zero version": `{"id":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d05","version":1,"entries":[{"amount":"1","balance_before":"0","balance_after":"1","version":0}]}`,
	} {
		if _, err := ParseTransactionEvent([]byte(payload)); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestParseHoldEventMovesOnHold(t *testing.T) {
	base := `"id":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d0b","ledger_id":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d01","account_id":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d03","amount":"20000","asset":"BRL","balance_key":"default","committed_amount":"0","version":1,"created_at":"2026-12-13T18:55:54.079Z"`
	for status, want := range map[string]int64{"pending": 20000, "committed": -20000, "canceled": -20000} {
		payload := `{` + base + `,"status":"` + status + `","balance_version":8,"settled_at":"2026-12-13T19:00:00Z"}`
		event, err := ParseHoldEvent([]byte(payload))
		if err != nil {
			t.Fatal(err)
		}
		change := event.Change
		if event.Hold.Status != status || event.Hold.Version != 1 || event.Hold.AccountID != change.AccountID || string(event.Hold.Body) != payload {
			t.Errorf("%s: hold = %+v", status, event.Hold)
		}
		if change.OnHoldDelta != want || change.Version != 8 || change.PostedAfter != nil {
			t.Errorf("%s: change = %+v", status, change)
		}
		if status != "pending" && change.ChangedAt.Hour() != 19 {
			t.Errorf("%s: want the settlement time, got %s", status, change.ChangedAt)
		}
	}
	if _, err := ParseHoldEvent([]byte(`{` + base + `,"status":"expired","balance_version":8}`)); err == nil {
		t.Error("want error for an unknown status")
	}
	if _, err := ParseHoldEvent([]byte(`{` + base + `,"status":"pending","balance_version":0}`)); err == nil {
		t.Error("want error without balance_version")
	}
	if _, err := ParseHoldEvent([]byte(`{"amount":"1","status":"pending","balance_version":1}`)); err == nil {
		t.Error("want error without id or version")
	}
}

func TestParseExpiredHoldEventReleasesOnHold(t *testing.T) {
	expired := `{"id":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d0b","ledger_id":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d01","account_id":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d03","amount":"20000","asset":"BRL","balance_key":"default","committed_amount":"0","version":2,"created_at":"2026-12-13T18:55:54.079Z","status":"canceled","cancel_reason":"expired","balance_version":8,"settled_at":"2026-12-13T19:00:00Z"}`
	event, err := ParseHoldEvent([]byte(expired))
	if err != nil || event.Change.OnHoldDelta != -20000 || event.Change.ChangedAt.Hour() != 19 || string(event.Hold.Body) != expired {
		t.Fatalf("expired hold event: %+v, %v", event, err)
	}
}

func TestParseOverdraftLimitEvent(t *testing.T) {
	limit, err := ParseOverdraftLimitEvent([]byte(`{"account_id":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d03","asset":"BRL","balance_key":"default","overdraft_limit":"500"}`), 4)
	if err != nil {
		t.Fatal(err)
	}
	if limit.Limit == nil || *limit.Limit != 500 || limit.Version != 4 {
		t.Errorf("limit = %+v", limit)
	}
	removed, err := ParseOverdraftLimitEvent([]byte(`{"account_id":"01937e1a-7b20-7c10-8a5e-1f6a2b3c4d03","asset":"BRL","balance_key":"default"}`), 5)
	if err != nil || removed.Limit != nil {
		t.Errorf("want no limit, got %+v %v", removed, err)
	}
}
