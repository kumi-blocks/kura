package contract

import (
	"encoding/json"
	"errors"
	"fmt"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-labs/kumi-core/go/ids"

	"github.com/kumi-labs/core-kura/internal/platform/contractkit"
	"github.com/kumi-labs/core-kura/internal/projection/domain"
)

func ParseLedgerEvent(data []byte) (domain.Ledger, error) {
	var body ledgerrest.Ledger
	snapshot, err := decodeSnapshot(data, &body, "ledger", func() (ledgerrest.Id, int64) { return body.Id, body.Version })
	return domain.Ledger{Snapshot: snapshot}, err
}

func ParseAssetEvent(data []byte) (domain.Asset, error) {
	var body ledgerrest.Asset
	snapshot, err := decodeSnapshot(data, &body, "asset", func() (ledgerrest.Id, int64) { return body.Id, body.Version })
	if err == nil && body.Code == "" {
		err = errors.New("asset payload without code")
	}
	return domain.Asset{Snapshot: snapshot, Code: body.Code}, err
}

func ParseAccountEvent(data []byte) (domain.Account, error) {
	var body ledgerrest.Account
	snapshot, err := decodeSnapshot(data, &body, "account", func() (ledgerrest.Id, int64) { return body.Id, body.Version })
	if err != nil {
		return domain.Account{}, err
	}
	account := domain.Account{
		Snapshot: snapshot, LedgerID: contractkit.FromID(body.LedgerId), ExternalID: body.ExternalId, Alias: body.Alias,
	}
	if body.HolderId != nil {
		holderID := contractkit.FromID(*body.HolderId)
		account.HolderID = &holderID
	}
	if account.LedgerID.IsNil() {
		return domain.Account{}, errors.New("account payload without ledger_id")
	}
	return account, nil
}

func ParseRouteEvent(data []byte) (domain.Route, error) {
	var body ledgerrest.Route
	snapshot, err := decodeSnapshot(data, &body, "route", func() (ledgerrest.Id, int64) { return body.Id, body.Version })
	if err != nil {
		return domain.Route{}, err
	}
	route := domain.Route{Snapshot: snapshot, LedgerID: contractkit.FromID(body.LedgerId), Code: body.Code}
	if route.LedgerID.IsNil() || route.Code == "" {
		return domain.Route{}, errors.New("route payload without ledger_id or code")
	}
	route.Key = route.Code
	return route, nil
}

func ParseFeePackageEvent(data []byte) (domain.FeePackage, error) {
	var body ledgerrest.FeePackage
	snapshot, err := decodeSnapshot(data, &body, "fee package", func() (ledgerrest.Id, int64) { return body.Id, body.Version })
	if err != nil {
		return domain.FeePackage{}, err
	}
	pkg := domain.FeePackage{Snapshot: snapshot, LedgerID: contractkit.FromID(body.LedgerId), RouteCode: body.RouteCode}
	if pkg.LedgerID.IsNil() || pkg.RouteCode == "" {
		return domain.FeePackage{}, errors.New("fee package payload without ledger_id or route_code")
	}
	return pkg, nil
}

func ParseHolderEvent(data []byte) (domain.Holder, error) {
	var body ledgerrest.Holder
	snapshot, err := decodeSnapshot(data, &body, "holder", func() (ledgerrest.Id, int64) { return body.Id, body.Version })
	return domain.Holder{Snapshot: snapshot, Type: string(body.Type), Status: string(body.Status)}, err
}

func ParseScheduledTransactionEvent(data []byte) (domain.ScheduledTransaction, error) {
	var body ledgerrest.ScheduledTransaction
	snapshot, err := decodeSnapshot(data, &body, "scheduled transaction", func() (ledgerrest.Id, int64) { return body.Id, body.Version })
	if err != nil {
		return domain.ScheduledTransaction{}, err
	}
	scheduled := domain.ScheduledTransaction{
		Snapshot: snapshot, LedgerID: contractkit.FromID(body.LedgerId), Status: string(body.Status), ExternalID: body.ExternalId,
	}
	if scheduled.LedgerID.IsNil() || !body.Status.Valid() {
		return domain.ScheduledTransaction{}, errors.New("scheduled transaction payload without ledger_id or a known status")
	}
	return scheduled, nil
}

func decodeSnapshot(data []byte, body any, name string, readIdentity func() (ledgerrest.Id, int64)) (domain.Snapshot, error) {
	if err := json.Unmarshal(data, body); err != nil {
		return domain.Snapshot{}, fmt.Errorf("decode %s payload: %w", name, err)
	}
	rawID, version := readIdentity()
	id := contractkit.FromID(rawID)
	if id == ids.Nil || version < 1 {
		return domain.Snapshot{}, fmt.Errorf("%s payload without id or version", name)
	}
	return domain.Snapshot{ID: id, Version: version, Body: data}, nil
}
