package contract

import (
	"strconv"

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/kura/internal/platform/contractkit"
)

func ToFeeSimulation(p domain.Posting) apitypes.FeeSimulation {
	out := apitypes.FeeSimulation{
		LedgerID:     contractkit.ToID(p.LedgerID),
		RouteCode:    p.RouteCode,
		RouteVersion: p.RouteVersion,
		Legs:         make([]apitypes.SimulatedLeg, 0, len(p.Legs)),
	}
	if p.Route != nil {
		out.Amount = strconv.FormatInt(p.Route.Amount, 10)
	}
	if p.FeeVersion > 0 {
		out.FeeVersion = &p.FeeVersion
	}
	for _, leg := range p.Legs {
		out.Legs = append(out.Legs, apitypes.SimulatedLeg{
			AccountID:  contractkit.ToID(leg.AccountID),
			Kind:       apitypes.EntryKind(leg.ReadKind()),
			Direction:  apitypes.Direction(leg.Direction),
			Amount:     strconv.FormatInt(leg.Amount, 10),
			Asset:      string(leg.Asset),
			BalanceKey: leg.BalanceKey,
		})
	}
	return out
}
