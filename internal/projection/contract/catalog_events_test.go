package contract

import (
	"testing"
)

const (
	catalogID     = "01937e1a-7b20-7c10-8a5e-1f6a2b3c4d01"
	catalogLedger = "01937e1a-7b20-7c10-8a5e-1f6a2b3c4d02"
	catalogHolder = "01937e1a-7b20-7c10-8a5e-1f6a2b3c4d03"
)

func TestParseAccountEventReadsItsFilters(t *testing.T) {
	account, err := ParseAccountEvent([]byte(`{"id":"` + catalogID + `","ledger_id":"` + catalogLedger + `","holder_id":"` + catalogHolder + `","external_id":"e-1","alias":"@a","version":2}`))
	if err != nil {
		t.Fatal(err)
	}
	if account.Version != 2 || account.LedgerID.String() != catalogLedger || account.HolderID.String() != catalogHolder ||
		*account.ExternalID != "e-1" || account.Alias != "@a" {
		t.Errorf("account = %+v", account)
	}
}

func TestParseRouteAndFeePackageEventsReadTheirRoute(t *testing.T) {
	route, err := ParseRouteEvent([]byte(`{"id":"` + catalogID + `","ledger_id":"` + catalogLedger + `","code":"pix.out","version":3}`))
	if err != nil || route.Code != "pix.out" || route.Key != "pix.out" || route.Version != 3 {
		t.Errorf("route = %+v %v", route, err)
	}
	pkg, err := ParseFeePackageEvent([]byte(`{"id":"` + catalogID + `","ledger_id":"` + catalogLedger + `","route_code":"pix.out","version":1}`))
	if err != nil || pkg.RouteCode != "pix.out" || pkg.LedgerID.String() != catalogLedger {
		t.Errorf("fee package = %+v %v", pkg, err)
	}
}

func TestParseHolderAssetAndLedgerEvents(t *testing.T) {
	holder, err := ParseHolderEvent([]byte(`{"id":"` + catalogID + `","type":"company","status":"inactive","version":4}`))
	if err != nil || holder.Type != "company" || holder.Status != "inactive" || holder.Version != 4 {
		t.Errorf("holder = %+v %v", holder, err)
	}
	asset, err := ParseAssetEvent([]byte(`{"id":"` + catalogID + `","code":"BRL","version":1}`))
	if err != nil || asset.Code != "BRL" {
		t.Errorf("asset = %+v %v", asset, err)
	}
	ledger, err := ParseLedgerEvent([]byte(`{"id":"` + catalogID + `","name":"main","version":1}`))
	if err != nil || ledger.ID.String() != catalogID || len(ledger.Body) == 0 {
		t.Errorf("ledger = %+v %v", ledger, err)
	}
}

func TestParseCatalogEventsRejectBadPayloads(t *testing.T) {
	withID := `"id":"` + catalogID + `","version":1`
	for name, parse := range map[string]func() error{
		"ledger not json":        func() error { _, err := ParseLedgerEvent([]byte(`{`)); return err },
		"ledger without version": func() error { _, err := ParseLedgerEvent([]byte(`{"id":"` + catalogID + `"}`)); return err },
		"asset without code":     func() error { _, err := ParseAssetEvent([]byte(`{` + withID + `}`)); return err },
		"account without ledger": func() error { _, err := ParseAccountEvent([]byte(`{` + withID + `}`)); return err },
		"account without id":     func() error { _, err := ParseAccountEvent([]byte(`{"version":1}`)); return err },
		"route without code": func() error {
			_, err := ParseRouteEvent([]byte(`{` + withID + `,"ledger_id":"` + catalogLedger + `"}`))
			return err
		},
		"route not json": func() error { _, err := ParseRouteEvent([]byte(`[`)); return err },
		"fee package no route": func() error {
			_, err := ParseFeePackageEvent([]byte(`{` + withID + `,"ledger_id":"` + catalogLedger + `"}`))
			return err
		},
		"fee package not json": func() error { _, err := ParseFeePackageEvent([]byte(`[`)); return err },
		"holder without id":    func() error { _, err := ParseHolderEvent([]byte(`{"version":1}`)); return err },
		"scheduled without ledger": func() error {
			_, err := ParseScheduledTransactionEvent([]byte(`{` + withID + `,"status":"scheduled"}`))
			return err
		},
		"scheduled with unknown status": func() error {
			_, err := ParseScheduledTransactionEvent([]byte(`{` + withID + `,"ledger_id":"` + catalogLedger + `","status":"done"}`))
			return err
		},
	} {
		if parse() == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestParseScheduledTransactionEventReadsItsFilters(t *testing.T) {
	scheduled, err := ParseScheduledTransactionEvent([]byte(`{"id":"` + catalogID + `","ledger_id":"` + catalogLedger + `","status":"posted","external_id":"rent","version":2}`))
	if err != nil {
		t.Fatal(err)
	}
	if scheduled.Version != 2 || scheduled.LedgerID.String() != catalogLedger || scheduled.Status != "posted" || *scheduled.ExternalID != "rent" || len(scheduled.Body) == 0 {
		t.Errorf("scheduled = %+v", scheduled)
	}
}
