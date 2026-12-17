package httpapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/kura/internal/ledger/command"
	"github.com/kumi-blocks/kura/internal/ledger/contract"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/kura/internal/platform/contractkit"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/money"
)

const (
	headerIdempotentReplayed = "Idempotent-Replayed"
	minLegs                  = 2
	maxLegs                  = 100
	fromRouteTemplate        = "comes from the route template; do not send it with route_code"
)

var routeParamPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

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

func (t *TransactionRoutes) createTransaction(ctx context.Context, in *createTransactionInput) (*transactionReplayedOutput, error) {
	posting, err := buildPosting(in.Body)
	if err != nil {
		return nil, err
	}
	out, err := t.create.Execute(ctx, command.CreateTransactionInput{IdempotencyKey: in.IdempotencyKey, Posting: posting})
	if err != nil {
		return nil, markReplayedError(err, out.Replayed)
	}
	return &transactionReplayedOutput{IdempotentReplayed: markReplayed(out.Replayed), Body: contract.ToTransaction(out.Transaction)}, nil
}

// markReplayed sets Idempotent-Replayed only on a replay: a first answer carries no such header.
func markReplayed(replayed bool) *bool {
	if !replayed {
		return nil
	}
	return &replayed
}

func markReplayedError(err error, replayed bool) error {
	if !replayed {
		return err
	}
	return huma.ErrorWithHeaders(err, http.Header{headerIdempotentReplayed: {"true"}})
}

func buildPosting(body apitypes.CreateTransactionRequest) (domain.Posting, error) {
	var problems httpkit.FieldErrors
	posting := domain.Posting{
		LedgerID:    contractkit.FromID(body.LedgerId),
		ExternalID:  readOptional(body.ExternalId),
		Description: readOptional(body.Description),
		Metadata:    readMetadata(body.Metadata),
	}
	if body.GroupId != nil {
		posting.GroupID = contractkit.FromID(*body.GroupId)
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

func buildRouteCall(problems *httpkit.FieldErrors, body apitypes.CreateTransactionRequest) (*domain.RouteCall, error) {
	call := &domain.RouteCall{Code: *body.RouteCode, Accounts: map[string]ids.UUID{}}
	if body.Legs != nil {
		problems.Add("body.legs", fromRouteTemplate)
	}
	if body.RouteVersion != nil {
		call.Version = *body.RouteVersion
	}
	if body.Accounts != nil {
		accounts := *body.Accounts
		for _, param := range slices.Sorted(maps.Keys(accounts)) {
			if !routeParamPattern.MatchString(param) {
				problems.Add("body.accounts."+param, "must match "+routeParamPattern.String())
			}
			call.Accounts[param] = contractkit.FromID(accounts[param])
		}
	}
	if body.Amount == nil {
		problems.Add("body.amount", "is required with route_code")
		return call, nil
	}
	amount, err := parseAmount(problems, "body.amount", *body.Amount)
	call.Amount = amount
	return call, err
}

func buildLegs(problems *httpkit.FieldErrors, body apitypes.CreateTransactionRequest) ([]domain.Leg, error) {
	if body.Amount != nil {
		problems.Add("body.amount", "is only allowed with route_code")
	}
	if body.Accounts != nil {
		problems.Add("body.accounts", "is only allowed with route_code")
	}
	if body.RouteVersion != nil {
		problems.Add("body.route_version", "is only allowed with route_code")
	}
	if body.Legs == nil {
		problems.Add("body.legs", fmt.Sprintf("must have between %d and %d items", minLegs, maxLegs))
		return nil, nil
	}
	return buildLegList(problems, *body.Legs)
}

func buildLegList(problems *httpkit.FieldErrors, legs []apitypes.Leg) ([]domain.Leg, error) {
	parsed := make([]domain.Leg, 0, len(legs))
	var overflow error
	for i, leg := range legs {
		out, err := buildLeg(problems, fmt.Sprintf("body.legs[%d]", i), leg)
		if err != nil && overflow == nil {
			overflow = err
		}
		parsed = append(parsed, out)
	}
	return parsed, overflow
}

func buildLeg(problems *httpkit.FieldErrors, field string, leg apitypes.Leg) (domain.Leg, error) {
	out := domain.Leg{
		AccountID:  contractkit.FromID(leg.AccountId),
		Direction:  domain.Direction(leg.Direction),
		Asset:      money.Asset(leg.Asset),
		BalanceKey: domain.DefaultBalanceKey,
	}
	if leg.BalanceKey != nil {
		out.BalanceKey = *leg.BalanceKey
	}
	amount, err := parseAmount(problems, field+".amount", leg.Amount)
	out.Amount = amount
	return out, err
}

// parseAmount takes an amount the schema already checked as a positive integer string. One that does not fit a
// signed 64-bit integer is KURA-0013, not a field error.
func parseAmount(problems *httpkit.FieldErrors, field, raw string) (int64, error) {
	amount, err := strconv.ParseInt(raw, 10, 64)
	switch {
	case errors.Is(err, strconv.ErrRange) && amount > 0:
		return 0, errs.Newf(domain.ErrAmountOverflow, "%s does not fit a 64-bit integer.", field)
	case err != nil || amount <= 0:
		problems.Add(field, "must be a positive integer string in minor units")
		return 0, nil
	default:
		return amount, nil
	}
}

func readOptional(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func readMetadata(metadata *apitypes.Metadata) map[string]string {
	if metadata == nil {
		return nil
	}
	return *metadata
}
