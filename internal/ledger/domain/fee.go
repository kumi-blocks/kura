package domain

import (
	"slices"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/money"

	"github.com/kumi-blocks/kura/internal/fees/feesapi"
)

func (c RouteCall) BuildCharge(ledgerID ids.UUID, at time.Time) feesapi.Charge {
	return feesapi.Charge{LedgerID: ledgerID, RouteCode: c.Code, Amount: c.Amount, Accounts: c.Accounts, At: at}
}

func (p Posting) AppendFeeLegs(assessment feesapi.Assessment) Posting {
	p.FeeVersion = assessment.Version
	if len(assessment.Legs) == 0 {
		return p
	}
	p.Legs = slices.Clip(p.Legs)
	for _, leg := range assessment.Legs {
		p.Legs = append(p.Legs, Leg{
			AccountID:  leg.AccountID,
			Kind:       EntryKindFee,
			Direction:  Direction(leg.Direction),
			Amount:     leg.Amount,
			Asset:      money.Asset(leg.Asset),
			BalanceKey: leg.BalanceKey,
		})
	}
	return p
}
