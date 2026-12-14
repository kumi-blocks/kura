package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-labs/core-kura/internal/ledger/command"
	"github.com/kumi-labs/core-kura/internal/ledger/contract"
	"github.com/kumi-labs/core-kura/internal/ledger/domain"
	"github.com/kumi-labs/kumi-core/go/errs"
	"github.com/kumi-labs/kumi-core/go/ids"
	"github.com/kumi-labs/kumi-core/go/money"
	"go.opentelemetry.io/otel"

	"github.com/kumi-labs/core-kura/internal/platform/httpkit"
)

const (
	headerIdempotencyKey     = "Idempotency-Key"
	headerIdempotentReplayed = "Idempotent-Replayed"
	minLegs                  = 2
	maxLegs                  = 100
	maxDescriptionLength     = 500
	maxRouteAccounts         = 100
	maxExternalIDLength      = 255
	instrumentationName      = "github.com/kumi-labs/core-kura/internal/ledger/httpapi"
	fromRouteTemplate        = "comes from the route template; do not send it with route_code"
)

var (
	positiveAmountPattern = regexp.MustCompile(`^[1-9][0-9]*$`)
	routeCodePattern      = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)
	routeParamPattern     = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
)

type createTransactionBody struct {
	ledgerrest.CreateTransactionRequest
	Asset json.RawMessage `json:"asset,omitempty"`
}

type TransactionCreator interface {
	Execute(ctx context.Context, in command.CreateTransactionInput) (command.CreateTransactionOutput, error)
}

type TransactionRoutes struct {
	logger   *slog.Logger
	create   TransactionCreator
	simulate FeeSimulator
}

func NewTransactionRoutes(logger *slog.Logger, create TransactionCreator, simulate FeeSimulator) *TransactionRoutes {
	return &TransactionRoutes{logger: logger, create: create, simulate: simulate}
}

func (t *TransactionRoutes) CreateTransaction(w http.ResponseWriter, r *http.Request, _ ledgerrest.CreateTransactionParams) {
	t.createTransaction(w, r)
}

func (t *TransactionRoutes) SimulateFees(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.RouteCodePath) {
	t.simulateFees(w, r)
}

func (t *TransactionRoutes) createTransaction(w http.ResponseWriter, r *http.Request) {
	ctx, span := otel.Tracer(instrumentationName).Start(r.Context(), "handler.create_transaction")
	defer span.End()
	r = r.WithContext(ctx)

	input, err := readCreateTransactionInput(w, r)
	if err != nil {
		httpkit.WriteError(w, r, t.logger, err)
		return
	}
	out, err := t.create.Execute(ctx, input)
	if out.Replayed {
		w.Header().Set(headerIdempotentReplayed, "true")
	}
	if err != nil {
		t.logFailure(ctx, err)
		httpkit.WriteError(w, r, t.logger, err)
		return
	}
	if err := httpkit.WriteJSON(w, http.StatusCreated, contract.ToTransaction(out.Transaction)); err != nil {
		t.logger.WarnContext(ctx, "write response failed", "error", err)
	}
}

func (t *TransactionRoutes) logFailure(ctx context.Context, err error) {
	if e, ok := errs.As(err); ok && e.Definition().Status < http.StatusInternalServerError {
		return
	}
	t.logger.ErrorContext(ctx, "create transaction failed", "error", err)
}

func readCreateTransactionInput(w http.ResponseWriter, r *http.Request) (command.CreateTransactionInput, error) {
	key, err := readRequiredIdempotencyKey(r)
	if err != nil {
		return command.CreateTransactionInput{}, err
	}
	var body createTransactionBody
	if decodeErr := httpkit.DecodeBody(w, r, &body, "ledger_id"); decodeErr != nil {
		return command.CreateTransactionInput{}, decodeErr
	}
	if assetErr := checkAsset(body); assetErr != nil {
		return command.CreateTransactionInput{}, assetErr
	}
	posting, err := buildPosting(body.CreateTransactionRequest)
	if err != nil {
		return command.CreateTransactionInput{}, err
	}
	return command.CreateTransactionInput{IdempotencyKey: key, Posting: posting}, nil
}

func readRequiredIdempotencyKey(r *http.Request) (string, error) {
	if r.Header.Get(headerIdempotencyKey) == "" {
		return "", errs.New(errs.IdempotencyKeyRequired, "")
	}
	if err := httpkit.CheckIdempotencyKey(r); err != nil {
		return "", err
	}
	return r.Header.Get(headerIdempotencyKey), nil
}

func buildPosting(body ledgerrest.CreateTransactionRequest) (domain.Posting, error) {
	var problems httpkit.FieldErrors
	problems.CheckOptionalLength("external_id", body.ExternalId, 1, maxExternalIDLength)
	problems.CheckOptionalLength("description", body.Description, 0, maxDescriptionLength)
	problems.CheckMetadata(body.Metadata)
	posting := domain.Posting{
		LedgerID:    ids.UUID(body.LedgerId),
		ExternalID:  readOptional(body.ExternalId),
		Description: readOptional(body.Description),
		Metadata:    httpkit.ReadMetadata(body.Metadata),
	}
	if body.GroupId != nil {
		posting.GroupID = ids.UUID(*body.GroupId)
	}
	if body.Noted != nil {
		posting.Noted = *body.Noted
	}
	var overflow error
	if body.RouteCode != nil {
		posting.Route, overflow = buildRouteCall(&problems, body)
	} else {
		posting.Legs, overflow = buildLegs(&problems, body)
	}
	if err := problems.ToError(); err != nil {
		return domain.Posting{}, err
	}
	if overflow != nil {
		return domain.Posting{}, overflow
	}
	return posting, nil
}

func checkAsset(body createTransactionBody) error {
	if body.Asset == nil {
		return nil
	}
	var problems httpkit.FieldErrors
	if body.RouteCode != nil {
		problems.Add("asset", fromRouteTemplate)
	} else {
		problems.Add("asset", "is not a known field")
	}
	return problems.ToError()
}

func buildRouteCall(problems *httpkit.FieldErrors, body ledgerrest.CreateTransactionRequest) (*domain.RouteCall, error) {
	call := &domain.RouteCall{Code: *body.RouteCode, Accounts: map[string]ids.UUID{}}
	problems.CheckPattern("route_code", call.Code, routeCodePattern)
	if body.Legs != nil {
		problems.Add("legs", fromRouteTemplate)
	}
	if body.RouteVersion != nil {
		if *body.RouteVersion < 1 {
			problems.Add("route_version", "must be at least 1")
		}
		call.Version = *body.RouteVersion
	}
	if body.Accounts != nil {
		if len(*body.Accounts) > maxRouteAccounts {
			problems.Add("accounts", fmt.Sprintf("must have at most %d entries", maxRouteAccounts))
		}
		for param, accountID := range *body.Accounts {
			problems.CheckPattern("accounts."+param, param, routeParamPattern)
			call.Accounts[param] = ids.UUID(accountID)
		}
	}
	if body.Amount == nil {
		problems.Add("amount", "is required with route_code")
		return call, nil
	}
	amount, err := parseAmount(problems, "amount", *body.Amount, "")
	call.Amount = amount
	return call, err
}

func buildLegs(problems *httpkit.FieldErrors, body ledgerrest.CreateTransactionRequest) ([]domain.Leg, error) {
	if body.Amount != nil {
		problems.Add("amount", "is only allowed with route_code")
	}
	if body.Accounts != nil {
		problems.Add("accounts", "is only allowed with route_code")
	}
	if body.RouteVersion != nil {
		problems.Add("route_version", "is only allowed with route_code")
	}
	var legs []ledgerrest.Leg
	if body.Legs != nil {
		legs = *body.Legs
	}
	if n := len(legs); n < minLegs || n > maxLegs {
		problems.Add("legs", fmt.Sprintf("must have between %d and %d items", minLegs, maxLegs))
	}
	parsed := make([]domain.Leg, 0, len(legs))
	var overflow error
	for i, leg := range legs {
		out, err := buildLeg(problems, fmt.Sprintf("legs[%d]", i), leg)
		if err != nil && overflow == nil {
			overflow = err
		}
		parsed = append(parsed, out)
	}
	return parsed, overflow
}

func buildLeg(problems *httpkit.FieldErrors, field string, leg ledgerrest.Leg) (domain.Leg, error) {
	out := domain.Leg{
		AccountID:  ids.UUID(leg.AccountId),
		Direction:  domain.Direction(leg.Direction),
		Asset:      money.Asset(leg.Asset),
		BalanceKey: domain.DefaultBalanceKey,
	}
	if !leg.Direction.Valid() {
		problems.Add(field+".direction", "must be debit or credit")
	}
	problems.CheckPattern(field+".asset", leg.Asset, httpkit.AssetCodePattern)
	if leg.BalanceKey != nil {
		problems.CheckPattern(field+".balance_key", *leg.BalanceKey, httpkit.BalanceKeyPattern)
		out.BalanceKey = *leg.BalanceKey
	}
	amount, err := parseAmount(problems, field+".amount", leg.Amount, leg.Asset)
	out.Amount = amount
	return out, err
}

func parseAmount(problems *httpkit.FieldErrors, field, raw, asset string) (int64, error) {
	if !positiveAmountPattern.MatchString(raw) {
		problems.Add(field, "must be a positive integer string in minor units")
		return 0, nil
	}
	amount, err := money.Parse(raw, assetOrPlaceholder(asset))
	switch {
	case errors.Is(err, money.ErrOverflow):
		return 0, errs.Newf(domain.ErrAmountOverflow, "%s does not fit a 64-bit integer.", field)
	case err == nil:
		return amount.Amount(), nil
	default:
		problems.Add(field, "must be a positive integer string in minor units")
		return 0, nil
	}
}

func assetOrPlaceholder(asset string) string {
	if httpkit.AssetCodePattern.MatchString(asset) {
		return asset
	}
	return "XX"
}

func readOptional(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
