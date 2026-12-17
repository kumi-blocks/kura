package httpapi

import (
	"context"

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/kura/internal/ledger/command"
	"github.com/kumi-blocks/kura/internal/ledger/contract"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/kura/internal/platform/contractkit"
)

type FeeSimulator interface {
	Execute(ctx context.Context, in command.SimulateFeesInput) (domain.Posting, error)
}

func (t *TransactionRoutes) simulateFees(ctx context.Context, in *simulateFeesInput) (*feeSimulationOutput, error) {
	posting, err := buildPosting(apitypes.CreateTransactionRequest{
		LedgerId:     contractkit.ToID(in.LedgerID),
		RouteCode:    &in.RouteCode,
		RouteVersion: in.Body.RouteVersion,
		Amount:       &in.Body.Amount,
		Accounts:     in.Body.Accounts,
	})
	if err != nil {
		return nil, err
	}
	simulated, err := t.simulate.Execute(ctx, command.SimulateFeesInput{Posting: posting})
	if err != nil {
		return nil, err
	}
	return &feeSimulationOutput{Body: contract.ToFeeSimulation(simulated)}, nil
}
