package httpapi

import (
	"context"
	"net/http"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-labs/core-kura/internal/ledger/command"
	"github.com/kumi-labs/core-kura/internal/ledger/contract"
	"github.com/kumi-labs/core-kura/internal/ledger/domain"
	"go.opentelemetry.io/otel"

	"github.com/kumi-labs/core-kura/internal/platform/contractkit"
	"github.com/kumi-labs/core-kura/internal/platform/httpkit"
)

type FeeSimulator interface {
	Execute(ctx context.Context, in command.SimulateFeesInput) (domain.Posting, error)
}

func (t *TransactionRoutes) simulateFees(w http.ResponseWriter, r *http.Request) {
	ctx, span := otel.Tracer(instrumentationName).Start(r.Context(), "handler.simulate_fees")
	defer span.End()
	r = r.WithContext(ctx)

	input, err := readSimulateFeesInput(w, r)
	if err != nil {
		httpkit.WriteError(w, r, t.logger, err)
		return
	}
	posting, err := t.simulate.Execute(ctx, input)
	if err != nil {
		t.logFailure(ctx, err)
		httpkit.WriteError(w, r, t.logger, err)
		return
	}
	if err := httpkit.WriteJSON(w, http.StatusOK, contract.ToFeeSimulation(posting)); err != nil {
		t.logger.WarnContext(ctx, "write response failed", "error", err)
	}
}

func readSimulateFeesInput(w http.ResponseWriter, r *http.Request) (command.SimulateFeesInput, error) {
	ledgerID, err := httpkit.ReadPathID(r, "ledger_id")
	if err != nil {
		return command.SimulateFeesInput{}, err
	}
	routeCode := r.PathValue("route_code")
	var body ledgerrest.SimulateFeesRequest
	if decodeErr := httpkit.DecodeBody(w, r, &body, "amount"); decodeErr != nil {
		return command.SimulateFeesInput{}, decodeErr
	}
	posting, err := buildPosting(ledgerrest.CreateTransactionRequest{
		LedgerId:     contractkit.ToID(ledgerID),
		RouteCode:    &routeCode,
		RouteVersion: body.RouteVersion,
		Amount:       &body.Amount,
		Accounts:     body.Accounts,
	})
	if err != nil {
		return command.SimulateFeesInput{}, err
	}
	return command.SimulateFeesInput{Posting: posting}, nil
}
