package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-labs/core-kura/internal/ledger/command"
	"github.com/kumi-labs/core-kura/internal/ledger/contract"
	"github.com/kumi-labs/kumi-core/go/errs"
	"go.opentelemetry.io/otel"

	"github.com/kumi-labs/core-kura/internal/platform/httpkit"
)

const scheduledTransactionIDParam = "scheduled_transaction_id"

type ScheduledTransactionCreator interface {
	Execute(ctx context.Context, in command.CreateScheduledTransactionInput) (command.ScheduledTransactionOutput, error)
}

type ScheduledTransactionCanceler interface {
	Execute(ctx context.Context, in command.CancelScheduledTransactionInput) (command.ScheduledTransactionOutput, error)
}

type ScheduledTransactionRoutes struct {
	logger *slog.Logger
	create ScheduledTransactionCreator
	cancel ScheduledTransactionCanceler
}

func NewScheduledTransactionRoutes(logger *slog.Logger, create ScheduledTransactionCreator, cancel ScheduledTransactionCanceler) *ScheduledTransactionRoutes {
	return &ScheduledTransactionRoutes{logger: logger, create: create, cancel: cancel}
}

func (s *ScheduledTransactionRoutes) CreateScheduledTransaction(w http.ResponseWriter, r *http.Request, _ ledgerrest.CreateScheduledTransactionParams) {
	s.createScheduledTransaction(w, r)
}

func (s *ScheduledTransactionRoutes) CancelScheduledTransaction(w http.ResponseWriter, r *http.Request, _ ledgerrest.ScheduledTransactionId, _ ledgerrest.CancelScheduledTransactionParams) {
	s.cancelScheduledTransaction(w, r)
}

func (s *ScheduledTransactionRoutes) createScheduledTransaction(w http.ResponseWriter, r *http.Request) {
	ctx, span := otel.Tracer(instrumentationName).Start(r.Context(), "handler.create_scheduled_transaction")
	defer span.End()
	r = r.WithContext(ctx)

	input, err := readCreateScheduledTransactionInput(w, r)
	if err != nil {
		httpkit.WriteError(w, r, s.logger, err)
		return
	}
	out, err := s.create.Execute(ctx, input)
	s.writeResult(w, r, "create scheduled transaction", out, err, http.StatusCreated)
}

func (s *ScheduledTransactionRoutes) cancelScheduledTransaction(w http.ResponseWriter, r *http.Request) {
	ctx, span := otel.Tracer(instrumentationName).Start(r.Context(), "handler.cancel_scheduled_transaction")
	defer span.End()
	r = r.WithContext(ctx)

	if err := httpkit.CheckIdempotencyKey(r); err != nil {
		httpkit.WriteError(w, r, s.logger, err)
		return
	}
	id, err := httpkit.ReadPathID(r, scheduledTransactionIDParam)
	if err != nil {
		httpkit.WriteError(w, r, s.logger, err)
		return
	}
	out, err := s.cancel.Execute(ctx, command.CancelScheduledTransactionInput{IdempotencyKey: r.Header.Get(headerIdempotencyKey), ScheduledTransactionID: id})
	s.writeResult(w, r, "cancel scheduled transaction", out, err, http.StatusOK)
}

func (s *ScheduledTransactionRoutes) writeResult(w http.ResponseWriter, r *http.Request, operation string, out command.ScheduledTransactionOutput, err error, status int) {
	ctx := r.Context()
	if out.Replayed {
		w.Header().Set(headerIdempotentReplayed, "true")
	}
	if err != nil {
		if e, ok := errs.As(err); !ok || e.Definition().Status >= http.StatusInternalServerError {
			s.logger.ErrorContext(ctx, "scheduled transaction request failed", "operation", operation, "error", err)
		}
		httpkit.WriteError(w, r, s.logger, err)
		return
	}
	if err := httpkit.WriteJSON(w, status, contract.ToScheduledTransaction(out.ScheduledTransaction)); err != nil {
		s.logger.WarnContext(ctx, "write response failed", "error", err)
	}
}

func readCreateScheduledTransactionInput(w http.ResponseWriter, r *http.Request) (command.CreateScheduledTransactionInput, error) {
	key, err := readRequiredIdempotencyKey(r)
	if err != nil {
		return command.CreateScheduledTransactionInput{}, err
	}
	var body ledgerrest.CreateScheduledTransactionRequest
	if decodeErr := httpkit.DecodeBody(w, r, &body, "ledger_id", "execute_at"); decodeErr != nil {
		return command.CreateScheduledTransactionInput{}, decodeErr
	}
	posting, err := buildPosting(ledgerrest.CreateTransactionRequest{
		Accounts:     body.Accounts,
		Amount:       body.Amount,
		Description:  body.Description,
		ExternalId:   body.ExternalId,
		GroupId:      body.GroupId,
		LedgerId:     body.LedgerId,
		Legs:         body.Legs,
		Metadata:     body.Metadata,
		RouteCode:    body.RouteCode,
		RouteVersion: body.RouteVersion,
	})
	if err != nil {
		return command.CreateScheduledTransactionInput{}, err
	}
	return command.CreateScheduledTransactionInput{
		IdempotencyKey: key,
		ExecuteAt:      body.ExecuteAt.UTC().Truncate(time.Millisecond),
		Posting:        posting,
	}, nil
}
