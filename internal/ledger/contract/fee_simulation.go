package contract

import (
	"strconv"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-labs/core-kura/internal/ledger/domain"
	"github.com/kumi-labs/core-kura/internal/platform/contractkit"
)

func ToFeeSimulation(p domain.Posting) ledgerrest.FeeSimulation {
	out := ledgerrest.FeeSimulation{
		LedgerId:     contractkit.ToID(p.LedgerID),
		RouteCode:    p.RouteCode,
		RouteVersion: p.RouteVersion,
		Legs:         make([]ledgerrest.SimulatedLeg, 0, len(p.Legs)),
	}
	if p.Route != nil {
		out.Amount = strconv.FormatInt(p.Route.Amount, 10)
	}
	if p.FeeVersion > 0 {
		out.FeeVersion = &p.FeeVersion
	}
	for _, leg := range p.Legs {
		out.Legs = append(out.Legs, ledgerrest.SimulatedLeg{
			AccountId:  contractkit.ToID(leg.AccountID),
			Kind:       ledgerrest.EntryKind(leg.ReadKind()),
			Direction:  ledgerrest.Direction(leg.Direction),
			Amount:     strconv.FormatInt(leg.Amount, 10),
			Asset:      string(leg.Asset),
			BalanceKey: leg.BalanceKey,
		})
	}
	return out
}
