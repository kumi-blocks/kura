package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/page"

	"github.com/kumi-blocks/kura/internal/projection/domain"
)

var _ domain.CatalogReadModel = (*Store)(nil)

const (
	selectLatestRoute = `SELECT code, version, body FROM route_versions
		WHERE ledger_id = $1 AND code = $2 AND ($3::bigint = 0 OR version = $3)
		ORDER BY version DESC LIMIT 1`
	selectRoutePage = `SELECT code, version, body FROM (
		    SELECT DISTINCT ON (code) code, version, body FROM route_versions
		    WHERE ledger_id = $1
		    ORDER BY code, version DESC
		) latest
		WHERE ($2::text IS NULL OR code COLLATE "C" > $2::text COLLATE "C")
		ORDER BY code COLLATE "C" LIMIT $3`
	// ledgerBody reads a ledger projected before ledgers had a timezone as UTC, the zone its days were always in.
	ledgerBody = `jsonb_build_object('timezone', 'UTC') || body`

	selectLatestFeePackage = `SELECT route_code, version, body FROM fee_package_versions
		WHERE ledger_id = $1 AND route_code = $2 AND ($3::bigint = 0 OR version = $3)
		ORDER BY version DESC LIMIT 1`
)

func (s *Store) SaveLedger(ctx context.Context, ledger domain.Ledger) error {
	return s.saveSnapshot(ctx, "save_ledger",
		`INSERT INTO ledgers (id, tenant_id, version, body)
		 VALUES ($1, current_setting('kumi.tenant_id')::uuid, $2, $3)
		 ON CONFLICT (id, tenant_id) DO UPDATE
		 SET version = excluded.version, body = excluded.body, projected_at = now()
		 WHERE ledgers.version < excluded.version`,
		ledger.ID, ledger.Version, ledger.Body)
}

func (s *Store) SaveAsset(ctx context.Context, asset domain.Asset) error {
	return s.saveSnapshot(ctx, "save_asset",
		`INSERT INTO assets (id, tenant_id, code, version, body)
		 VALUES ($1, current_setting('kumi.tenant_id')::uuid, $2, $3, $4)
		 ON CONFLICT (id, tenant_id) DO UPDATE
		 SET version = excluded.version, body = excluded.body, projected_at = now()
		 WHERE assets.version < excluded.version`,
		asset.ID, asset.Code, asset.Version, asset.Body)
}

func (s *Store) SaveAccount(ctx context.Context, account domain.Account) error {
	return s.saveSnapshot(ctx, "save_account",
		`INSERT INTO accounts (id, tenant_id, ledger_id, holder_id, external_id, alias, version, body)
		 VALUES ($1, current_setting('kumi.tenant_id')::uuid, $2, $3, $4, $5, $6, $7)
		 ON CONFLICT (id, tenant_id) DO UPDATE
		 SET holder_id = excluded.holder_id, external_id = excluded.external_id, alias = excluded.alias,
		     version = excluded.version, body = excluded.body, projected_at = now()
		 WHERE accounts.version < excluded.version`,
		account.ID, account.LedgerID, account.HolderID, account.ExternalID, account.Alias, account.Version, account.Body)
}

func (s *Store) SaveRoute(ctx context.Context, route domain.Route) error {
	return s.saveSnapshot(ctx, "save_route",
		`INSERT INTO route_versions (ledger_id, code, version, tenant_id, body)
		 VALUES ($1, $2, $3, current_setting('kumi.tenant_id')::uuid, $4)
		 ON CONFLICT DO NOTHING`,
		route.LedgerID, route.Code, route.Version, route.Body)
}

func (s *Store) SaveFeePackage(ctx context.Context, pkg domain.FeePackage) error {
	return s.saveSnapshot(ctx, "save_fee_package",
		`INSERT INTO fee_package_versions (ledger_id, route_code, version, tenant_id, body)
		 VALUES ($1, $2, $3, current_setting('kumi.tenant_id')::uuid, $4)
		 ON CONFLICT DO NOTHING`,
		pkg.LedgerID, pkg.RouteCode, pkg.Version, pkg.Body)
}

func (s *Store) SaveHolder(ctx context.Context, holder domain.Holder) error {
	return s.saveSnapshot(ctx, "save_holder",
		`INSERT INTO holders (id, tenant_id, type, status, version, body)
		 VALUES ($1, current_setting('kumi.tenant_id')::uuid, $2, $3, $4, $5)
		 ON CONFLICT (id, tenant_id) DO UPDATE
		 SET type = excluded.type, status = excluded.status, version = excluded.version, body = excluded.body, projected_at = now()
		 WHERE holders.version < excluded.version`,
		holder.ID, holder.Type, holder.Status, holder.Version, holder.Body)
}

func (s *Store) saveSnapshot(ctx context.Context, operation, statement string, args ...any) error {
	return s.runOperation(ctx, operation, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, statement, args...)
		return err
	})
}

func (s *Store) GetLedger(ctx context.Context, id ids.UUID) (domain.Snapshot, error) {
	return s.getSnapshot(ctx, "get_ledger", fmt.Sprintf("ledger %s", id),
		`SELECT id, '', version, `+ledgerBody+` FROM ledgers WHERE id = $1`, id)
}

func (s *Store) ListLedgers(ctx context.Context, req page.Request) ([]domain.Snapshot, error) {
	return s.listSnapshots(ctx, "list_ledgers",
		`SELECT id, '', version, `+ledgerBody+` FROM ledgers
		 WHERE ($1::uuid IS NULL OR id < $1)
		 ORDER BY id DESC LIMIT $2`,
		readAfterID(req), req.FetchLimit())
}

func (s *Store) GetAsset(ctx context.Context, code string) (domain.Snapshot, error) {
	return s.getSnapshot(ctx, "get_asset", "asset "+code,
		`SELECT id, '', version, body FROM assets WHERE code = $1`, code)
}

func (s *Store) ListAssets(ctx context.Context, req page.Request) ([]domain.Snapshot, error) {
	return s.listSnapshots(ctx, "list_assets",
		`SELECT id, '', version, body FROM assets
		 WHERE ($1::uuid IS NULL OR id < $1)
		 ORDER BY id DESC LIMIT $2`,
		readAfterID(req), req.FetchLimit())
}

func (s *Store) GetAccount(ctx context.Context, id ids.UUID) (domain.Snapshot, error) {
	return s.getSnapshot(ctx, "get_account", fmt.Sprintf("account %s", id),
		`SELECT id, '', version, body FROM accounts WHERE id = $1`, id)
}

func (s *Store) ListAccounts(ctx context.Context, filter domain.AccountFilter, req page.Request) ([]domain.Snapshot, error) {
	return s.listSnapshots(ctx, "list_accounts",
		`SELECT id, '', version, body FROM accounts
		 WHERE ($1::uuid IS NULL OR id < $1)
		   AND ($2::uuid IS NULL OR ledger_id = $2)
		   AND ($3::text IS NULL OR external_id = $3)
		   AND ($4::text IS NULL OR alias = $4)
		   AND ($5::uuid IS NULL OR holder_id = $5)
		 ORDER BY id DESC LIMIT $6`,
		readAfterID(req), filter.LedgerID, filter.ExternalID, filter.Alias, filter.HolderID, req.FetchLimit())
}

func (s *Store) GetRoute(ctx context.Context, ref domain.RouteRef) (domain.Snapshot, error) {
	return s.getVersioned(ctx, "get_route", "route "+describeRouteRef(ref), selectLatestRoute, ref)
}

func (s *Store) ListRoutes(ctx context.Context, ledgerID ids.UUID, req page.Request) ([]domain.Snapshot, error) {
	var after any
	if req.After != nil {
		after = req.After.Key
	}
	var result []domain.Snapshot
	err := s.runReadOperation(ctx, "list_routes", func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, selectRoutePage, ledgerID, after, req.FetchLimit())
		if err != nil {
			return err
		}
		result, err = pgx.CollectRows(rows, scanVersioned)
		return err
	})
	return result, err
}

func (s *Store) GetFeePackage(ctx context.Context, ref domain.RouteRef) (domain.Snapshot, error) {
	return s.getVersioned(ctx, "get_fee_package", "fee package of route "+describeRouteRef(ref), selectLatestFeePackage, ref)
}

func (s *Store) GetHolder(ctx context.Context, id ids.UUID) (domain.Snapshot, error) {
	return s.getSnapshot(ctx, "get_holder", fmt.Sprintf("holder %s", id),
		`SELECT id, '', version, body FROM holders WHERE id = $1`, id)
}

func (s *Store) ListHolders(ctx context.Context, filter domain.HolderFilter, req page.Request) ([]domain.Snapshot, error) {
	return s.listSnapshots(ctx, "list_holders",
		`SELECT id, '', version, body FROM holders
		 WHERE ($1::uuid IS NULL OR id < $1)
		   AND ($2::text IS NULL OR type = $2)
		   AND ($3::text IS NULL OR status = $3)
		 ORDER BY id DESC LIMIT $4`,
		readAfterID(req), filter.Type, filter.Status, req.FetchLimit())
}

func (s *Store) getSnapshot(ctx context.Context, operation, name, statement string, args ...any) (domain.Snapshot, error) {
	var snapshot domain.Snapshot
	err := s.runReadOperation(ctx, operation, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		snapshot, err = scanSnapshot(tx.QueryRow(ctx, statement, args...))
		if errors.Is(err, pgx.ErrNoRows) {
			return errs.Newf(errs.NotFound, "%s not found", name)
		}
		return err
	})
	return snapshot, err
}

func (s *Store) listSnapshots(ctx context.Context, operation, statement string, args ...any) ([]domain.Snapshot, error) {
	var result []domain.Snapshot
	err := s.runReadOperation(ctx, operation, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, statement, args...)
		if err != nil {
			return err
		}
		result, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Snapshot, error) { return scanSnapshot(row) })
		return err
	})
	return result, err
}

func (s *Store) getVersioned(ctx context.Context, operation, name, statement string, ref domain.RouteRef) (domain.Snapshot, error) {
	var snapshot domain.Snapshot
	err := s.runReadOperation(ctx, operation, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, statement, ref.LedgerID, ref.Code, ref.Version)
		if err != nil {
			return err
		}
		snapshot, err = pgx.CollectExactlyOneRow(rows, scanVersioned)
		if errors.Is(err, pgx.ErrNoRows) {
			return errs.Newf(errs.NotFound, "%s not found", name)
		}
		return err
	})
	return snapshot, err
}

func scanSnapshot(row pgx.Row) (domain.Snapshot, error) {
	var s domain.Snapshot
	err := row.Scan(&s.ID, &s.Key, &s.Version, &s.Body)
	return s, err
}

// scanVersioned reads a route or fee package version, which the read model keys by its code.
func scanVersioned(row pgx.CollectableRow) (domain.Snapshot, error) {
	var s domain.Snapshot
	err := row.Scan(&s.Key, &s.Version, &s.Body)
	return s, err
}

func describeRouteRef(ref domain.RouteRef) string {
	if ref.Version == 0 {
		return ref.Code
	}
	return fmt.Sprintf("%s version %d", ref.Code, ref.Version)
}
