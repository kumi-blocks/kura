package contract

import (
	"encoding/json"
	"errors"
	"fmt"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/kumi-labs/core-kura/internal/platform/contractkit"
	"github.com/kumi-labs/core-kura/internal/projection/domain"
)

type dailyCloseCompleted struct {
	ledgerrest.DailyClose
	Parts *int64 `json:"parts"`
}

type dailyCloseBalances struct {
	LedgerID ledgerrest.Id                  `json:"ledger_id"`
	Day      openapi_types.Date             `json:"day"`
	Part     int64                          `json:"part"`
	Parts    int64                          `json:"parts"`
	Balances []ledgerrest.DailyCloseBalance `json:"balances"`
}

// ParseDailyCloseCompletedEvent reads the summary of a close. The stored body is the DailyClose of the contract,
// without the parts count that only the projection needs.
func ParseDailyCloseCompletedEvent(data []byte) (domain.DailyClose, error) {
	var payload dailyCloseCompleted
	if err := json.Unmarshal(data, &payload); err != nil {
		return domain.DailyClose{}, fmt.Errorf("decode daily close payload: %w", err)
	}
	ledgerID := contractkit.FromID(payload.LedgerId)
	if ledgerID.IsNil() || payload.Day.IsZero() || payload.Parts == nil || *payload.Parts < 0 {
		return domain.DailyClose{}, errors.New("daily close payload without ledger_id, day or parts")
	}
	body, err := json.Marshal(payload.DailyClose)
	if err != nil {
		return domain.DailyClose{}, fmt.Errorf("encode daily close: %w", err)
	}
	return domain.DailyClose{LedgerID: ledgerID, Day: payload.Day.Time, Parts: *payload.Parts, Body: body}, nil
}

func ParseDailyCloseBalancesEvent(data []byte) (domain.DailyCloseBalancesPart, error) {
	var payload dailyCloseBalances
	if err := json.Unmarshal(data, &payload); err != nil {
		return domain.DailyCloseBalancesPart{}, fmt.Errorf("decode daily close balances payload: %w", err)
	}
	ledgerID := contractkit.FromID(payload.LedgerID)
	if ledgerID.IsNil() || payload.Day.IsZero() || payload.Part < 1 || payload.Part > payload.Parts {
		return domain.DailyCloseBalancesPart{}, errors.New("daily close balances payload without ledger_id, day or a part within parts")
	}
	part := domain.DailyCloseBalancesPart{
		LedgerID: ledgerID, Day: payload.Day.Time, Part: payload.Part, Parts: payload.Parts,
		Balances: make([]domain.DailyCloseBalance, 0, len(payload.Balances)),
	}
	for i, b := range payload.Balances {
		if contractkit.FromID(b.AccountId).IsNil() || b.Asset == "" || b.BalanceKey == "" {
			return domain.DailyCloseBalancesPart{}, fmt.Errorf("balances[%d] without account_id, asset or balance_key", i)
		}
		body, err := json.Marshal(b)
		if err != nil {
			return domain.DailyCloseBalancesPart{}, fmt.Errorf("encode daily close balance: %w", err)
		}
		part.Balances = append(part.Balances, domain.DailyCloseBalance{
			BalanceRef: domain.BalanceRef{AccountID: contractkit.FromID(b.AccountId), Asset: b.Asset, BalanceKey: b.BalanceKey},
			Body:       body,
		})
	}
	return part, nil
}
