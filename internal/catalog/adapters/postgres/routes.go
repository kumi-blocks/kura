package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-labs/kumi-core/go/errs"
	"github.com/kumi-labs/kumi-core/go/ids"
	"github.com/kumi-labs/kumi-core/go/page"

	"github.com/kumi-labs/core-kura/internal/catalog/domain"
)

const (
	routeColumns = "id, ledger_id, code, version, status, description, legs, metadata, created_at"

	selectLatestRoute = `SELECT ` + routeColumns + ` FROM accounting_routes
WHERE ledger_id = $1 AND code = $2
ORDER BY version DESC LIMIT 1`

	selectRouteVersion = `SELECT ` + routeColumns + ` FROM accounting_routes
WHERE ledger_id = $1 AND code = $2 AND version = $3`

	selectRoutePage = `SELECT ` + routeColumns + ` FROM (
    SELECT DISTINCT ON (code) ` + routeColumns + ` FROM accounting_routes
    WHERE ledger_id = $1
    ORDER BY code, version DESC
) latest
WHERE ($2::text IS NULL OR code > $2)
ORDER BY code LIMIT $3`

	selectRouteAccounts = `SELECT id FROM accounts WHERE ledger_id = $1 AND id = ANY($2)`
)

type storedRouteAmount struct {
	Source      string `json:"source"`
	Value       int64  `json:"value,omitempty"`
	BasisPoints int64  `json:"basis_points,omitempty"`
}

type storedRouteLeg struct {
	Name         string            `json:"name"`
	AccountID    *ids.UUID         `json:"account_id,omitempty"`
	AccountParam string            `json:"account_param,omitempty"`
	Direction    string            `json:"direction"`
	Asset        string            `json:"asset"`
	BalanceKey   string            `json:"balance_key"`
	Amount       storedRouteAmount `json:"amount"`
}

func (s *Store) InsertRoute(ctx context.Context, route domain.Route) (domain.Route, error) {
	legs, err := encodeRouteLegs(route.Legs)
	if err != nil {
		return domain.Route{}, err
	}
	var created domain.Route
	err = s.runOperation(ctx, "insert_route", func(ctx context.Context, tx pgx.Tx) error {
		row := tx.QueryRow(ctx,
			`INSERT INTO accounting_routes (id, tenant_id, ledger_id, code, version, status, description, legs, metadata)
			 VALUES ($1, current_setting('kumi.tenant_id')::uuid, $2, $3, $4, $5, $6, $7, $8)
			 RETURNING `+routeColumns,
			route.ID, route.LedgerID, route.Code, route.Version, string(route.Status), route.Description, legs, nonNilMetadata(route.Metadata))
		var scanErr error
		created, scanErr = scanRoute(row)
		switch {
		case isPgError(scanErr, codeUniqueViolation):
			return errs.Newf(errs.Conflict, "route %s version %d already exists", route.Code, route.Version)
		case isPgError(scanErr, codeForeignKeyViolation):
			return errs.Newf(domain.ErrUnknownLedger, "ledger %s does not exist.", route.LedgerID)
		}
		return scanErr
	})
	return created, err
}

func (s *Store) LockLatestRoute(ctx context.Context, ledgerID ids.UUID, code string) (domain.Route, error) {
	return s.readRoute(ctx, "lock_latest_route", selectLatestRoute+" FOR UPDATE", code, ledgerID, code)
}

func (s *Store) GetRoute(ctx context.Context, ledgerID ids.UUID, code string) (domain.Route, error) {
	return s.readRoute(ctx, "get_route", selectLatestRoute, code, ledgerID, code)
}

func (s *Store) GetRouteVersion(ctx context.Context, ledgerID ids.UUID, code string, version int64) (domain.Route, error) {
	return s.readRoute(ctx, "get_route_version", selectRouteVersion, fmt.Sprintf("%s version %d", code, version), ledgerID, code, version)
}

func (s *Store) readRoute(ctx context.Context, operation, query, name string, args ...any) (domain.Route, error) {
	var route domain.Route
	err := s.runOperation(ctx, operation, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		route, err = scanRoute(tx.QueryRow(ctx, query, args...))
		if errors.Is(err, pgx.ErrNoRows) {
			return errs.Newf(errs.NotFound, "route %s not found", name)
		}
		return err
	})
	return route, err
}

func (s *Store) ListRoutes(ctx context.Context, ledgerID ids.UUID, req page.Request) ([]domain.Route, error) {
	var result []domain.Route
	err := s.runOperation(ctx, "list_routes", func(ctx context.Context, tx pgx.Tx) error {
		var after any
		if req.After != nil {
			after = req.After.Key
		}
		rows, err := tx.Query(ctx, selectRoutePage, ledgerID, after, req.FetchLimit())
		if err != nil {
			return err
		}
		result, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Route, error) { return scanRoute(row) })
		return err
	})
	return result, err
}

func (s *Store) CheckRouteReferences(ctx context.Context, ledgerID ids.UUID, accountIDs []ids.UUID, assets []string) error {
	return s.runOperation(ctx, "check_route_references", func(ctx context.Context, tx pgx.Tx) error {
		rules := NewPostingRules()
		if err := rules.CheckLedgerExists(ctx, tx, ledgerID); err != nil {
			return err
		}
		if err := rules.CheckAssetsExist(ctx, tx, assets); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, selectRouteAccounts, ledgerID, accountIDs)
		if err != nil {
			return err
		}
		found, err := pgx.CollectRows(rows, pgx.RowTo[ids.UUID])
		if err != nil {
			return err
		}
		for _, accountID := range accountIDs {
			if !slices.Contains(found, accountID) {
				return errs.Newf(domain.ErrUnknownAccount, "account %s does not exist in this ledger.", accountID)
			}
		}
		return nil
	})
}

func scanRoute(row pgx.Row) (domain.Route, error) {
	var (
		r    domain.Route
		legs []byte
	)
	if err := row.Scan(&r.ID, &r.LedgerID, &r.Code, &r.Version, &r.Status, &r.Description, &legs, &r.Metadata, &r.CreatedAt); err != nil {
		return domain.Route{}, err
	}
	decoded, err := decodeRouteLegs(legs)
	if err != nil {
		return domain.Route{}, err
	}
	r.Legs = decoded
	return r, nil
}

func encodeRouteLegs(legs []domain.RouteLeg) ([]byte, error) {
	stored := make([]storedRouteLeg, 0, len(legs))
	for _, leg := range legs {
		s := storedRouteLeg{
			Name:         leg.Name,
			AccountParam: leg.AccountParam,
			Direction:    string(leg.Direction),
			Asset:        leg.Asset,
			BalanceKey:   leg.BalanceKey,
			Amount:       storedRouteAmount{Source: string(leg.Amount.Source), Value: leg.Amount.Value, BasisPoints: leg.Amount.BasisPoints},
		}
		if !leg.AccountID.IsNil() {
			accountID := leg.AccountID
			s.AccountID = &accountID
		}
		stored = append(stored, s)
	}
	encoded, err := json.Marshal(stored)
	if err != nil {
		return nil, fmt.Errorf("postgres: encode route legs: %w", err)
	}
	return encoded, nil
}

func decodeRouteLegs(raw []byte) ([]domain.RouteLeg, error) {
	var stored []storedRouteLeg
	if err := json.Unmarshal(raw, &stored); err != nil {
		return nil, fmt.Errorf("postgres: decode route legs: %w", err)
	}
	legs := make([]domain.RouteLeg, 0, len(stored))
	for _, s := range stored {
		leg := domain.RouteLeg{
			Name:         s.Name,
			AccountParam: s.AccountParam,
			Direction:    domain.LegDirection(s.Direction),
			Asset:        s.Asset,
			BalanceKey:   s.BalanceKey,
			Amount:       domain.RouteAmount{Source: domain.RouteAmountSource(s.Amount.Source), Value: s.Amount.Value, BasisPoints: s.Amount.BasisPoints},
		}
		if s.AccountID != nil {
			leg.AccountID = *s.AccountID
		}
		legs = append(legs, leg)
	}
	return legs, nil
}
