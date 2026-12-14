package httpapi

import (
	"fmt"
	"net/http"
	"regexp"
	"strconv"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-labs/kumi-core/go/ids"

	"github.com/kumi-labs/core-kura/internal/catalog/command"
	"github.com/kumi-labs/core-kura/internal/catalog/contract"
	"github.com/kumi-labs/core-kura/internal/catalog/domain"
	"github.com/kumi-labs/core-kura/internal/platform/contractkit"

	"github.com/kumi-labs/core-kura/internal/platform/httpkit"
)

const maxDescriptionLength = 500

var (
	routeNamePattern     = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	positiveValuePattern = regexp.MustCompile(`^[1-9][0-9]*$`)
)

func (c *CatalogRoutes) createRoute(w http.ResponseWriter, r *http.Request) error {
	if err := httpkit.CheckIdempotencyKey(r); err != nil {
		return err
	}
	ledgerID, err := httpkit.ReadPathID(r, "ledger_id")
	if err != nil {
		return err
	}
	var body ledgerrest.CreateRouteRequest
	if decodeErr := httpkit.DecodeBody(w, r, &body, "code", "legs"); decodeErr != nil {
		return decodeErr
	}
	var problems httpkit.FieldErrors
	problems.CheckPattern("code", body.Code, httpkit.RouteCodePattern)
	draft := readRouteDraft(&problems, body.Description, body.Legs, body.Metadata)
	if problemsErr := problems.ToError(); problemsErr != nil {
		return problemsErr
	}
	route, err := c.useCases.CreateRoute.Execute(r.Context(), command.CreateRouteInput{LedgerID: ledgerID, Code: body.Code, Draft: draft})
	if err != nil {
		return err
	}
	return c.respond(r.Context(), w, http.StatusCreated, contract.ToRoute(route))
}

func (c *CatalogRoutes) updateRoute(w http.ResponseWriter, r *http.Request) error {
	if err := httpkit.CheckIdempotencyKey(r); err != nil {
		return err
	}
	ledgerID, code, err := readRoutePath(r)
	if err != nil {
		return err
	}
	var body ledgerrest.UpdateRouteRequest
	if decodeErr := httpkit.DecodeBody(w, r, &body, "legs"); decodeErr != nil {
		return decodeErr
	}
	var problems httpkit.FieldErrors
	draft := readRouteDraft(&problems, body.Description, body.Legs, body.Metadata)
	if problemsErr := problems.ToError(); problemsErr != nil {
		return problemsErr
	}
	route, err := c.useCases.UpdateRoute.Execute(r.Context(), command.UpdateRouteInput{LedgerID: ledgerID, Code: code, Draft: draft})
	if err != nil {
		return err
	}
	return c.respond(r.Context(), w, http.StatusOK, contract.ToRoute(route))
}

func (c *CatalogRoutes) deactivateRoute(w http.ResponseWriter, r *http.Request) error {
	if err := httpkit.CheckIdempotencyKey(r); err != nil {
		return err
	}
	ledgerID, code, err := readRoutePath(r)
	if err != nil {
		return err
	}
	route, err := c.useCases.DeactivateRoute.Execute(r.Context(), command.DeactivateRouteInput{LedgerID: ledgerID, Code: code})
	if err != nil {
		return err
	}
	return c.respond(r.Context(), w, http.StatusOK, contract.ToRoute(route))
}

func readRoutePath(r *http.Request) (ids.UUID, string, error) {
	ledgerID, err := httpkit.ReadPathID(r, "ledger_id")
	if err != nil {
		return ids.Nil, "", err
	}
	var problems httpkit.FieldErrors
	code := r.PathValue("route_code")
	problems.CheckPattern("route_code", code, httpkit.RouteCodePattern)
	return ledgerID, code, problems.ToError()
}

func readRouteDraft(problems *httpkit.FieldErrors, description *string, legs []ledgerrest.RouteLeg, metadata *ledgerrest.Metadata) domain.RouteDraft {
	problems.CheckOptionalLength("description", description, 0, maxDescriptionLength)
	problems.CheckMetadata(metadata)
	draft := domain.RouteDraft{Metadata: httpkit.ReadMetadata(metadata), Legs: make([]domain.RouteLeg, 0, len(legs))}
	if description != nil {
		draft.Description = *description
	}
	for i, leg := range legs {
		draft.Legs = append(draft.Legs, readRouteLeg(problems, fmt.Sprintf("legs[%d]", i), leg))
	}
	return draft
}

func readRouteLeg(problems *httpkit.FieldErrors, field string, leg ledgerrest.RouteLeg) domain.RouteLeg {
	out := domain.RouteLeg{
		Name:       leg.Name,
		Direction:  domain.LegDirection(leg.Direction),
		Asset:      leg.Asset,
		BalanceKey: domain.DefaultBalanceKey,
		Amount:     domain.RouteAmount{Source: domain.RouteAmountSource(leg.Amount.Source)},
	}
	problems.CheckPattern(field+".name", leg.Name, routeNamePattern)
	if !leg.Direction.Valid() {
		problems.Add(field+".direction", "must be debit or credit")
	}
	problems.CheckPattern(field+".asset", leg.Asset, httpkit.AssetCodePattern)
	if leg.BalanceKey != nil {
		problems.CheckPattern(field+".balance_key", *leg.BalanceKey, httpkit.BalanceKeyPattern)
		out.BalanceKey = *leg.BalanceKey
	}
	if leg.AccountId != nil {
		out.AccountID = contractkit.FromID(*leg.AccountId)
	}
	if leg.AccountParam != nil {
		problems.CheckPattern(field+".account_param", *leg.AccountParam, routeNamePattern)
		out.AccountParam = *leg.AccountParam
	}
	if leg.Amount.Value != nil {
		out.Amount.Value = readPositiveValue(problems, field+".amount.value", *leg.Amount.Value)
	}
	if leg.Amount.BasisPoints != nil {
		out.Amount.BasisPoints = int64(*leg.Amount.BasisPoints)
	}
	return out
}

func readPositiveValue(problems *httpkit.FieldErrors, field, raw string) int64 {
	value, err := strconv.ParseInt(raw, 10, 64)
	if !positiveValuePattern.MatchString(raw) || err != nil {
		problems.Add(field, "must be a positive integer string that fits a signed 64-bit integer")
		return 0
	}
	return value
}
