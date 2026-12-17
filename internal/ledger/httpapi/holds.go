package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	ledgerrest "github.com/kumi-blocks/kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-blocks/kura/internal/ledger/command"
	"github.com/kumi-blocks/kura/internal/ledger/contract"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/money"
	"go.opentelemetry.io/otel"

	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

const holdIDParam = "hold_id"

type HoldCreator interface {
	Execute(ctx context.Context, in command.CreateHoldInput) (command.HoldOutput, error)
}

type HoldCommitter interface {
	Execute(ctx context.Context, in command.CommitHoldInput) (command.CommitHoldOutput, error)
}

type HoldCanceler interface {
	Execute(ctx context.Context, in command.CancelHoldInput) (command.HoldOutput, error)
}

type HoldRoutes struct {
	logger *slog.Logger
	create HoldCreator
	commit HoldCommitter
	cancel HoldCanceler
}

func NewHoldRoutes(logger *slog.Logger, create HoldCreator, commit HoldCommitter, cancel HoldCanceler) *HoldRoutes {
	return &HoldRoutes{logger: logger, create: create, commit: commit, cancel: cancel}
}

func (h *HoldRoutes) CreateHold(w http.ResponseWriter, r *http.Request, _ ledgerrest.CreateHoldParams) {
	h.createHold(w, r)
}

func (h *HoldRoutes) CommitHold(w http.ResponseWriter, r *http.Request, _ ledgerrest.HoldId, _ ledgerrest.CommitHoldParams) {
	h.commitHold(w, r)
}

func (h *HoldRoutes) CancelHold(w http.ResponseWriter, r *http.Request, _ ledgerrest.HoldId, _ ledgerrest.CancelHoldParams) {
	h.cancelHold(w, r)
}

func (h *HoldRoutes) createHold(w http.ResponseWriter, r *http.Request) {
	ctx, span := otel.Tracer(instrumentationName).Start(r.Context(), "handler.create_hold")
	defer span.End()
	r = r.WithContext(ctx)

	input, err := readCreateHoldInput(w, r)
	if err != nil {
		httpkit.WriteError(w, r, h.logger, err)
		return
	}
	out, err := h.create.Execute(ctx, input)
	h.writeResult(w, r, "create hold", out.Replayed, err, http.StatusCreated, func() any { return contract.ToHold(out.Hold) })
}

func (h *HoldRoutes) commitHold(w http.ResponseWriter, r *http.Request) {
	ctx, span := otel.Tracer(instrumentationName).Start(r.Context(), "handler.commit_hold")
	defer span.End()
	r = r.WithContext(ctx)

	input, err := readCommitHoldInput(w, r)
	if err != nil {
		httpkit.WriteError(w, r, h.logger, err)
		return
	}
	out, err := h.commit.Execute(ctx, input)
	h.writeResult(w, r, "commit hold", out.Replayed, err, http.StatusOK, func() any {
		return contract.ToCommitHoldResult(out.Result.Hold, out.Result.Transaction)
	})
}

func (h *HoldRoutes) cancelHold(w http.ResponseWriter, r *http.Request) {
	ctx, span := otel.Tracer(instrumentationName).Start(r.Context(), "handler.cancel_hold")
	defer span.End()
	r = r.WithContext(ctx)

	key, err := readRequiredIdempotencyKey(r)
	if err != nil {
		httpkit.WriteError(w, r, h.logger, err)
		return
	}
	holdID, err := httpkit.ReadPathID(r, holdIDParam)
	if err != nil {
		httpkit.WriteError(w, r, h.logger, err)
		return
	}
	out, err := h.cancel.Execute(ctx, command.CancelHoldInput{IdempotencyKey: key, HoldID: holdID})
	h.writeResult(w, r, "cancel hold", out.Replayed, err, http.StatusOK, func() any { return contract.ToHold(out.Hold) })
}

func (h *HoldRoutes) writeResult(w http.ResponseWriter, r *http.Request, operation string, replayed bool, err error, status int, buildBody func() any) {
	ctx := r.Context()
	if replayed {
		w.Header().Set(headerIdempotentReplayed, "true")
	}
	if err != nil {
		if e, ok := errs.As(err); !ok || e.Definition().Status >= http.StatusInternalServerError {
			h.logger.ErrorContext(ctx, "hold request failed", "operation", operation, "error", err)
		}
		httpkit.WriteError(w, r, h.logger, err)
		return
	}
	if err := httpkit.WriteJSON(w, status, buildBody()); err != nil {
		h.logger.WarnContext(ctx, "write response failed", "error", err)
	}
}

func readCreateHoldInput(w http.ResponseWriter, r *http.Request) (command.CreateHoldInput, error) {
	key, err := readRequiredIdempotencyKey(r)
	if err != nil {
		return command.CreateHoldInput{}, err
	}
	var body ledgerrest.CreateHoldRequest
	if decodeErr := httpkit.DecodeBody(w, r, &body, "ledger_id", "account_id", "amount", "asset"); decodeErr != nil {
		return command.CreateHoldInput{}, decodeErr
	}
	request, err := buildHoldRequest(body)
	if err != nil {
		return command.CreateHoldInput{}, err
	}
	return command.CreateHoldInput{IdempotencyKey: key, Request: request}, nil
}

func buildHoldRequest(body ledgerrest.CreateHoldRequest) (domain.HoldRequest, error) {
	var problems httpkit.FieldErrors
	problems.CheckOptionalLength("external_id", body.ExternalId, 1, maxExternalIDLength)
	problems.CheckOptionalLength("description", body.Description, 0, maxDescriptionLength)
	problems.CheckMetadata(body.Metadata)
	problems.CheckPattern("asset", body.Asset, httpkit.AssetCodePattern)
	request := domain.HoldRequest{
		LedgerID:    ids.UUID(body.LedgerId),
		AccountID:   ids.UUID(body.AccountId),
		Asset:       money.Asset(body.Asset),
		BalanceKey:  domain.DefaultBalanceKey,
		ExternalID:  readOptional(body.ExternalId),
		Description: readOptional(body.Description),
		Metadata:    httpkit.ReadMetadata(body.Metadata),
	}
	if body.BalanceKey != nil {
		problems.CheckPattern("balance_key", *body.BalanceKey, httpkit.BalanceKeyPattern)
		request.BalanceKey = *body.BalanceKey
	}
	if body.ExpiresAt != nil {
		expiresAt := body.ExpiresAt.UTC().Truncate(time.Millisecond)
		request.ExpiresAt = &expiresAt
	}
	amount, overflow := parseAmount(&problems, "amount", body.Amount, body.Asset)
	request.Amount = amount
	if err := problems.ToError(); err != nil {
		return domain.HoldRequest{}, err
	}
	if overflow != nil {
		return domain.HoldRequest{}, overflow
	}
	return request, nil
}

func readCommitHoldInput(w http.ResponseWriter, r *http.Request) (command.CommitHoldInput, error) {
	key, err := readRequiredIdempotencyKey(r)
	if err != nil {
		return command.CommitHoldInput{}, err
	}
	holdID, err := httpkit.ReadPathID(r, holdIDParam)
	if err != nil {
		return command.CommitHoldInput{}, err
	}
	var body ledgerrest.CommitHoldRequest
	if decodeErr := httpkit.DecodeBody(w, r, &body); decodeErr != nil {
		return command.CommitHoldInput{}, decodeErr
	}
	posting, err := buildPosting(ledgerrest.CreateTransactionRequest{
		Accounts:     body.Accounts,
		Amount:       body.Amount,
		Description:  body.Description,
		ExternalId:   body.ExternalId,
		GroupId:      body.GroupId,
		Legs:         body.Legs,
		Metadata:     body.Metadata,
		RouteCode:    body.RouteCode,
		RouteVersion: body.RouteVersion,
	})
	if err != nil {
		return command.CommitHoldInput{}, err
	}
	return command.CommitHoldInput{IdempotencyKey: key, HoldID: holdID, Posting: posting}, nil
}
