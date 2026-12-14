package httpapi

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-labs/core-kura/internal/ledger/command"
	"github.com/kumi-labs/core-kura/internal/ledger/contract"
	"github.com/kumi-labs/core-kura/internal/ledger/domain"
	"github.com/kumi-labs/kumi-core/go/errs"
	"go.opentelemetry.io/otel"

	"github.com/kumi-labs/core-kura/internal/platform/httpkit"
)

const transactionIDParam = "transaction_id"

type TransactionReverser interface {
	Execute(ctx context.Context, in command.ReverseTransactionInput) (command.CreateTransactionOutput, error)
}

type ReversalRoutes struct {
	logger  *slog.Logger
	reverse TransactionReverser
}

func NewReversalRoutes(logger *slog.Logger, reverse TransactionReverser) *ReversalRoutes {
	return &ReversalRoutes{logger: logger, reverse: reverse}
}

func (rr *ReversalRoutes) ReverseTransaction(w http.ResponseWriter, r *http.Request, _ ledgerrest.TransactionId, _ ledgerrest.ReverseTransactionParams) {
	rr.reverseTransaction(w, r)
}

func (rr *ReversalRoutes) reverseTransaction(w http.ResponseWriter, r *http.Request) {
	ctx, span := otel.Tracer(instrumentationName).Start(r.Context(), "handler.reverse_transaction")
	defer span.End()
	r = r.WithContext(ctx)

	input, err := readReverseTransactionInput(w, r)
	if err != nil {
		httpkit.WriteError(w, r, rr.logger, err)
		return
	}
	out, err := rr.reverse.Execute(ctx, input)
	if out.Replayed {
		w.Header().Set(headerIdempotentReplayed, "true")
	}
	if err != nil {
		if e, ok := errs.As(err); !ok || e.Definition().Status >= http.StatusInternalServerError {
			rr.logger.ErrorContext(ctx, "reverse transaction failed", "error", err)
		}
		httpkit.WriteError(w, r, rr.logger, err)
		return
	}
	if err := httpkit.WriteJSON(w, http.StatusCreated, contract.ToTransaction(out.Transaction)); err != nil {
		rr.logger.WarnContext(ctx, "write response failed", "error", err)
	}
}

func readReverseTransactionInput(w http.ResponseWriter, r *http.Request) (command.ReverseTransactionInput, error) {
	key, err := readRequiredIdempotencyKey(r)
	if err != nil {
		return command.ReverseTransactionInput{}, err
	}
	transactionID, err := httpkit.ReadPathID(r, transactionIDParam)
	if err != nil {
		return command.ReverseTransactionInput{}, err
	}
	var body ledgerrest.ReverseTransactionRequest
	if decodeErr := httpkit.DecodeBody(w, r, &body); decodeErr != nil {
		return command.ReverseTransactionInput{}, decodeErr
	}
	request, err := buildReversalRequest(body)
	if err != nil {
		return command.ReverseTransactionInput{}, err
	}
	request.TransactionID = transactionID
	return command.ReverseTransactionInput{IdempotencyKey: key, Request: request}, nil
}

func buildReversalRequest(body ledgerrest.ReverseTransactionRequest) (domain.ReversalRequest, error) {
	var problems httpkit.FieldErrors
	problems.CheckOptionalLength("external_id", body.ExternalId, 1, maxExternalIDLength)
	problems.CheckOptionalLength("description", body.Description, 0, maxDescriptionLength)
	problems.CheckMetadata(body.Metadata)
	request := domain.ReversalRequest{
		ExternalID:  readOptional(body.ExternalId),
		Description: readOptional(body.Description),
		Metadata:    httpkit.ReadMetadata(body.Metadata),
	}
	var overflow error
	if body.Legs != nil {
		if n := len(*body.Legs); n < minLegs || n > maxLegs {
			problems.Add("legs", fmt.Sprintf("must have between %d and %d items", minLegs, maxLegs))
		}
		for i, leg := range *body.Legs {
			parsed, err := buildLeg(&problems, fmt.Sprintf("legs[%d]", i), ledgerrest.Leg(leg))
			if err != nil && overflow == nil {
				overflow = err
			}
			request.Legs = append(request.Legs, parsed)
		}
	}
	if err := problems.ToError(); err != nil {
		return domain.ReversalRequest{}, err
	}
	if overflow != nil {
		return domain.ReversalRequest{}, overflow
	}
	return request, nil
}
