package contract

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-labs/kumi-core/go/ids"

	"github.com/kumi-labs/core-kura/internal/platform/contractkit"
	"github.com/kumi-labs/core-kura/internal/projection/domain"
)

type TransactionEvent struct {
	Transaction domain.Transaction
	Entries     []domain.StatementEntry
	Changes     []domain.BalanceChange
}

func ParseTransactionEvent(data []byte) (TransactionEvent, error) {
	var body ledgerrest.Transaction
	if err := json.Unmarshal(data, &body); err != nil {
		return TransactionEvent{}, fmt.Errorf("decode transaction payload: %w", err)
	}
	id := contractkit.FromID(body.Id)
	if id.IsNil() || body.Version < 1 {
		return TransactionEvent{}, errors.New("transaction payload without id or version")
	}
	event := TransactionEvent{
		Transaction: domain.Transaction{ID: id, Version: body.Version, CreatedAt: body.CreatedAt, Body: data},
		Entries:     make([]domain.StatementEntry, 0, len(body.Entries)),
		Changes:     make([]domain.BalanceChange, 0, len(body.Entries)),
	}
	if body.Type == ledgerrest.Noted {
		return event, nil
	}
	description := ""
	if body.Description != nil {
		description = *body.Description
	}
	for i, e := range body.Entries {
		entry, err := parseEntry(e, id, description, body.CreatedAt)
		if err != nil {
			return TransactionEvent{}, fmt.Errorf("entries[%d]: %w", i, err)
		}
		posted := entry.BalanceAfter
		event.Entries = append(event.Entries, entry)
		event.Changes = append(event.Changes, domain.BalanceChange{
			BalanceRef: entry.BalanceRef, Version: entry.Version, SourceID: entry.EntryID,
			PostedAfter: &posted, ChangedAt: body.CreatedAt,
		})
	}
	return event, nil
}

func parseEntry(e ledgerrest.Entry, transactionID ids.UUID, description string, createdAt time.Time) (domain.StatementEntry, error) {
	amount, err := parseAmount("amount", e.Amount)
	if err != nil {
		return domain.StatementEntry{}, err
	}
	if e.BalanceBefore == nil || e.BalanceAfter == nil || e.Version == nil {
		return domain.StatementEntry{}, errors.New("posted entry without balance_before, balance_after or version")
	}
	before, err := parseAmount("balance_before", *e.BalanceBefore)
	if err != nil {
		return domain.StatementEntry{}, err
	}
	after, err := parseAmount("balance_after", *e.BalanceAfter)
	if err != nil {
		return domain.StatementEntry{}, err
	}
	if *e.Version < 1 {
		return domain.StatementEntry{}, fmt.Errorf("version %d is not positive", *e.Version)
	}
	return domain.StatementEntry{
		BalanceRef:    buildBalanceRef(e.AccountId, e.Asset, e.BalanceKey),
		Version:       *e.Version,
		EntryID:       contractkit.FromID(e.Id),
		TransactionID: transactionID,
		Kind:          string(e.Kind),
		Direction:     string(e.Direction),
		Amount:        amount,
		BalanceBefore: before,
		BalanceAfter:  after,
		Description:   description,
		CreatedAt:     createdAt,
	}, nil
}

type HoldEvent struct {
	Hold   domain.Hold
	Change domain.BalanceChange
}

// ParseHoldEvent reads the hold and its effect on on_hold: a pending hold reserves its amount, and a
// committed or canceled one releases it. The posted side of a commit comes from its transaction event.
func ParseHoldEvent(data []byte) (HoldEvent, error) {
	var hold ledgerrest.Hold
	if err := json.Unmarshal(data, &hold); err != nil {
		return HoldEvent{}, fmt.Errorf("decode hold payload: %w", err)
	}
	id := contractkit.FromID(hold.Id)
	if id.IsNil() || hold.Version < 1 {
		return HoldEvent{}, errors.New("hold payload without id or version")
	}
	amount, err := parseAmount("amount", hold.Amount)
	if err != nil {
		return HoldEvent{}, err
	}
	if hold.BalanceVersion < 1 {
		return HoldEvent{}, fmt.Errorf("hold balance_version %d is not positive", hold.BalanceVersion)
	}
	change := domain.BalanceChange{
		BalanceRef: buildBalanceRef(hold.AccountId, hold.Asset, hold.BalanceKey),
		Version:    hold.BalanceVersion,
		SourceID:   id,
		ChangedAt:  hold.CreatedAt,
	}
	switch hold.Status {
	case ledgerrest.HoldStatusPending:
		change.OnHoldDelta = amount
	case ledgerrest.HoldStatusCommitted, ledgerrest.HoldStatusCanceled:
		change.OnHoldDelta = -amount
		if hold.SettledAt != nil {
			change.ChangedAt = *hold.SettledAt
		}
	default:
		return HoldEvent{}, fmt.Errorf("unknown hold status %q", hold.Status)
	}
	return HoldEvent{
		Hold: domain.Hold{
			ID: id, Version: hold.Version, AccountID: change.AccountID, Status: string(hold.Status),
			ExternalID: hold.ExternalId, CreatedAt: hold.CreatedAt, Body: data,
		},
		Change: change,
	}, nil
}

func ParseOverdraftLimitEvent(data []byte, version int64) (domain.OverdraftLimit, error) {
	var balance ledgerrest.Balance
	if err := json.Unmarshal(data, &balance); err != nil {
		return domain.OverdraftLimit{}, fmt.Errorf("decode balance payload: %w", err)
	}
	limit := domain.OverdraftLimit{BalanceRef: buildBalanceRef(balance.AccountId, balance.Asset, balance.BalanceKey), Version: version}
	if balance.OverdraftLimit != nil {
		value, err := parseAmount("overdraft_limit", *balance.OverdraftLimit)
		if err != nil {
			return domain.OverdraftLimit{}, err
		}
		limit.Limit = &value
	}
	return limit, nil
}

func buildBalanceRef(accountID ledgerrest.Id, asset, key string) domain.BalanceRef {
	if key == "" {
		key = domain.DefaultBalanceKey
	}
	return domain.BalanceRef{AccountID: contractkit.FromID(accountID), Asset: asset, BalanceKey: key}
}

func parseAmount(field, raw string) (int64, error) {
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s %q is not a 64-bit integer", field, raw)
	}
	return value, nil
}
