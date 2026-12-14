package domain

import (
	"context"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/kumi-labs/kumi-core/go/errs"
	"github.com/kumi-labs/kumi-core/go/ids"
	"github.com/kumi-labs/kumi-core/go/page"
)

const (
	AggregateRoute       = "route"
	FullShareBasisPoints = 10000
	minRouteLegs         = 2
	maxRouteLegs         = 100
)

type RouteStatus string

const (
	RouteStatusActive   RouteStatus = "active"
	RouteStatusInactive RouteStatus = "inactive"
)

type LegDirection string

const (
	LegDebit  LegDirection = "debit"
	LegCredit LegDirection = "credit"
)

type RouteAmountSource string

const (
	RouteAmountFromCall RouteAmountSource = "amount"
	RouteAmountFixed    RouteAmountSource = "fixed"
	RouteAmountShare    RouteAmountSource = "share"
)

type RouteAmount struct {
	Source      RouteAmountSource
	Value       int64
	BasisPoints int64
}

type RouteLeg struct {
	Name         string
	AccountID    ids.UUID
	AccountParam string
	Direction    LegDirection
	Asset        string
	BalanceKey   string
	Amount       RouteAmount
}

type Route struct {
	ID          ids.UUID
	LedgerID    ids.UUID
	Code        string
	Version     int64
	Status      RouteStatus
	Description string
	Legs        []RouteLeg
	Metadata    map[string]string
	CreatedAt   time.Time
}

type RouteDraft struct {
	Description string
	Legs        []RouteLeg
	Metadata    map[string]string
}

type RouteRepository interface {
	InsertRoute(ctx context.Context, route Route) (Route, error)
	LockLatestRoute(ctx context.Context, ledgerID ids.UUID, code string) (Route, error)
	GetRoute(ctx context.Context, ledgerID ids.UUID, code string) (Route, error)
	GetRouteVersion(ctx context.Context, ledgerID ids.UUID, code string, version int64) (Route, error)
	ListRoutes(ctx context.Context, ledgerID ids.UUID, req page.Request) ([]Route, error)
	CheckRouteReferences(ctx context.Context, ledgerID ids.UUID, accountIDs []ids.UUID, assets []string) error
}

type routeSide struct {
	asset     string
	direction LegDirection
}

func NewRoute(id, ledgerID ids.UUID, code string, draft RouteDraft) Route {
	return Route{
		ID:          id,
		LedgerID:    ledgerID,
		Code:        code,
		Version:     1,
		Status:      RouteStatusActive,
		Description: draft.Description,
		Legs:        draft.Legs,
		Metadata:    draft.Metadata,
	}
}

func (r Route) PublishVersion(id ids.UUID, draft RouteDraft) Route {
	next := NewRoute(id, r.LedgerID, r.Code, draft)
	next.Version = r.Version + 1
	return next
}

func (r Route) Deactivate(id ids.UUID) (Route, bool) {
	if r.Status == RouteStatusInactive {
		return r, false
	}
	next := r
	next.ID = id
	next.Version = r.Version + 1
	next.Status = RouteStatusInactive
	next.CreatedAt = time.Time{}
	return next, true
}

func (r Route) CheckActive() error {
	if r.Status != RouteStatusActive {
		return errs.Newf(ErrRouteInactive, "route %s is inactive.", r.Code)
	}
	return nil
}

func (r Route) Validate() error {
	var problems []errs.FieldError
	addProblem := func(field, message string) {
		problems = append(problems, errs.FieldError{Field: field, Code: errs.InvalidField.Code, Message: message})
	}
	if n := len(r.Legs); n < minRouteLegs || n > maxRouteLegs {
		addProblem("legs", fmt.Sprintf("must have between %d and %d items", minRouteLegs, maxRouteLegs))
	}
	seen := make(map[string]bool, len(r.Legs))
	for i, leg := range r.Legs {
		field := fmt.Sprintf("legs[%d]", i)
		if seen[leg.Name] {
			addProblem(field+".name", "must be unique in the route")
		}
		seen[leg.Name] = true
		if leg.AccountID.IsNil() == (leg.AccountParam == "") {
			addProblem(field, "must have exactly one of account_id and account_param")
		}
		if message := leg.Amount.checkShape(); message != "" {
			addProblem(field+".amount", message)
		}
	}
	if len(problems) > 0 {
		return errs.New(errs.ValidationFailed, "the route has invalid legs").WithFields(problems...)
	}
	return r.checkBalance()
}

func (a RouteAmount) checkShape() string {
	switch a.Source {
	case RouteAmountFromCall:
		if a.Value != 0 || a.BasisPoints != 0 {
			return "source amount takes neither value nor basis_points"
		}
	case RouteAmountFixed:
		if a.Value <= 0 || a.BasisPoints != 0 {
			return "source fixed needs a positive value and no basis_points"
		}
	case RouteAmountShare:
		if a.BasisPoints < 1 || a.BasisPoints > FullShareBasisPoints || a.Value != 0 {
			return "source share needs basis_points between 1 and 10000 and no value"
		}
	default:
		return "source must be amount, fixed or share"
	}
	return ""
}

func (r Route) checkBalance() error {
	coefficients := map[routeSide]int64{}
	fixed := map[routeSide]int64{}
	var assets []string
	for _, leg := range r.Legs {
		side := routeSide{asset: leg.Asset, direction: leg.Direction}
		if !slices.Contains(assets, leg.Asset) {
			assets = append(assets, leg.Asset)
		}
		switch leg.Amount.Source {
		case RouteAmountFromCall:
			coefficients[side] += FullShareBasisPoints
		case RouteAmountShare:
			coefficients[side] += leg.Amount.BasisPoints
		case RouteAmountFixed:
			if fixed[side] > math.MaxInt64-leg.Amount.Value {
				return errs.Newf(ErrUnbalancedRoute, "the fixed %s %s amounts overflow a 64-bit amount.", leg.Asset, leg.Direction)
			}
			fixed[side] += leg.Amount.Value
		}
	}
	for _, asset := range assets {
		debit, credit := routeSide{asset, LegDebit}, routeSide{asset, LegCredit}
		if coefficients[debit] != coefficients[credit] {
			return errs.Newf(ErrUnbalancedRoute, "%s debits take %d basis points of the amount and credits take %d.", asset, coefficients[debit], coefficients[credit])
		}
		if fixed[debit] != fixed[credit] {
			return errs.Newf(ErrUnbalancedRoute, "%s fixed debits are %d and fixed credits are %d.", asset, fixed[debit], fixed[credit])
		}
	}
	return nil
}

func (r Route) ListFixedAccountIDs() []ids.UUID {
	var accountIDs []ids.UUID
	for _, leg := range r.Legs {
		if !leg.AccountID.IsNil() {
			accountIDs = append(accountIDs, leg.AccountID)
		}
	}
	slices.SortFunc(accountIDs, func(a, b ids.UUID) int { return slices.Compare(a[:], b[:]) })
	return slices.Compact(accountIDs)
}

func (r Route) ListAssets() []string {
	assets := make([]string, 0, len(r.Legs))
	for _, leg := range r.Legs {
		assets = append(assets, leg.Asset)
	}
	slices.Sort(assets)
	return slices.Compact(assets)
}

func (r Route) ListAccountParams() []string {
	var params []string
	for _, leg := range r.Legs {
		if leg.AccountParam != "" {
			params = append(params, leg.AccountParam)
		}
	}
	slices.Sort(params)
	return slices.Compact(params)
}
