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

	"github.com/kumi-labs/core-kura/internal/catalog/catalogapi"
	"github.com/kumi-labs/core-kura/internal/fees/domain"
)

const (
	feePackageColumns = "id, ledger_id, route_code, version, status, description, fees, exemptions, metadata, created_at"

	selectLatestFeePackage = `SELECT ` + feePackageColumns + ` FROM fee_packages
WHERE ledger_id = $1 AND route_code = $2
ORDER BY version DESC LIMIT 1`

	selectFeePackageVersion = `SELECT ` + feePackageColumns + ` FROM fee_packages
WHERE ledger_id = $1 AND route_code = $2 AND version = $3`
)

type storedFeeAccount struct {
	AccountID    *ids.UUID `json:"account_id,omitempty"`
	AccountParam string    `json:"account_param,omitempty"`
	BalanceKey   string    `json:"balance_key"`
}

type storedFeeTier struct {
	FromAmount  int64 `json:"from_amount"`
	Fixed       int64 `json:"fixed"`
	BasisPoints int64 `json:"basis_points"`
}

type storedFee struct {
	Name    string           `json:"name"`
	Asset   string           `json:"asset"`
	Debit   storedFeeAccount `json:"debit"`
	Credit  storedFeeAccount `json:"credit"`
	Tiers   []storedFeeTier  `json:"tiers"`
	Minimum int64            `json:"minimum,omitempty"`
	Maximum int64            `json:"maximum,omitempty"`
}

type storedExemptions struct {
	AccountIDs   []ids.UUID `json:"account_ids"`
	HolderIDs    []ids.UUID `json:"holder_ids"`
	FreePerMonth int64      `json:"free_per_month"`
}

func (s *Store) InsertFeePackage(ctx context.Context, pkg domain.FeePackage) (domain.FeePackage, error) {
	fees, exemptions, err := encodeFeePackage(pkg)
	if err != nil {
		return domain.FeePackage{}, err
	}
	var created domain.FeePackage
	err = s.runOperation(ctx, "insert_fee_package", func(ctx context.Context, tx pgx.Tx) error {
		row := tx.QueryRow(ctx,
			`INSERT INTO fee_packages (id, tenant_id, ledger_id, route_code, version, status, description, fees, exemptions, metadata)
			 VALUES ($1, current_setting('kumi.tenant_id')::uuid, $2, $3, $4, $5, $6, $7, $8, $9)
			 RETURNING `+feePackageColumns,
			pkg.ID, pkg.LedgerID, pkg.RouteCode, pkg.Version, string(pkg.Status), pkg.Description, fees, exemptions, nonNilMetadata(pkg.Metadata))
		var scanErr error
		created, scanErr = scanFeePackage(row)
		switch {
		case isPgError(scanErr, codeUniqueViolation):
			return errs.Newf(errs.Conflict, "fee package of route %s version %d already exists", pkg.RouteCode, pkg.Version)
		case isPgError(scanErr, codeForeignKeyViolation):
			return errs.Newf(catalogapi.ErrUnknownLedger, "ledger %s does not exist.", pkg.LedgerID)
		}
		return scanErr
	})
	return created, err
}

func (s *Store) LockLatestFeePackage(ctx context.Context, ledgerID ids.UUID, routeCode string) (domain.FeePackage, bool, error) {
	var (
		pkg   domain.FeePackage
		found bool
	)
	err := s.runOperation(ctx, "lock_latest_fee_package", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		pkg, found, err = readLatestFeePackage(ctx, tx, ledgerID, routeCode, " FOR UPDATE")
		return err
	})
	return pkg, found, err
}

func (s *Store) GetFeePackage(ctx context.Context, ledgerID ids.UUID, routeCode string) (domain.FeePackage, error) {
	return s.readFeePackage(ctx, "get_fee_package", selectLatestFeePackage, routeCode, ledgerID, routeCode)
}

func (s *Store) GetFeePackageVersion(ctx context.Context, ledgerID ids.UUID, routeCode string, version int64) (domain.FeePackage, error) {
	return s.readFeePackage(ctx, "get_fee_package_version", selectFeePackageVersion, fmt.Sprintf("%s version %d", routeCode, version), ledgerID, routeCode, version)
}

func (s *Store) readFeePackage(ctx context.Context, operation, query, name string, args ...any) (domain.FeePackage, error) {
	var pkg domain.FeePackage
	err := s.runOperation(ctx, operation, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		pkg, err = scanFeePackage(tx.QueryRow(ctx, query, args...))
		if errors.Is(err, pgx.ErrNoRows) {
			return errs.Newf(errs.NotFound, "fee package of route %s not found", name)
		}
		return err
	})
	return pkg, err
}

func (s *Store) LoadLatestRoute(ctx context.Context, ledgerID ids.UUID, routeCode string) (catalogapi.Route, error) {
	var route catalogapi.Route
	err := s.runOperation(ctx, "load_latest_route", func(ctx context.Context, tx pgx.Tx) error {
		var err error
		route, err = s.rules.LoadRoute(ctx, tx, ledgerID, routeCode, 0)
		return err
	})
	return route, err
}

func (s *Store) CheckFeeReferences(ctx context.Context, ledgerID ids.UUID, accountIDs []ids.UUID, assets []string) error {
	return s.runOperation(ctx, "check_fee_references", func(ctx context.Context, tx pgx.Tx) error {
		if err := s.rules.CheckLedgerExists(ctx, tx, ledgerID); err != nil {
			return err
		}
		if err := s.rules.CheckAssetsExist(ctx, tx, assets); err != nil {
			return err
		}
		found, err := s.rules.LockPostingAccounts(ctx, tx, ledgerID, accountIDs)
		if err != nil {
			return err
		}
		for _, accountID := range accountIDs {
			if _, ok := found[accountID]; !ok {
				return errs.Newf(catalogapi.ErrUnknownAccount, "account %s does not exist in this ledger.", accountID)
			}
		}
		return nil
	})
}

func readLatestFeePackage(ctx context.Context, tx pgx.Tx, ledgerID ids.UUID, routeCode, lock string) (domain.FeePackage, bool, error) {
	pkg, err := scanFeePackage(tx.QueryRow(ctx, selectLatestFeePackage+lock, ledgerID, routeCode))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return domain.FeePackage{}, false, nil
	case err != nil:
		return domain.FeePackage{}, false, fmt.Errorf("postgres: read fee package: %w", err)
	}
	return pkg, true, nil
}

func scanFeePackage(row pgx.Row) (domain.FeePackage, error) {
	var (
		p                domain.FeePackage
		fees, exemptions []byte
	)
	if err := row.Scan(&p.ID, &p.LedgerID, &p.RouteCode, &p.Version, &p.Status, &p.Description, &fees, &exemptions, &p.Metadata, &p.CreatedAt); err != nil {
		return domain.FeePackage{}, err
	}
	if err := decodeFeePackage(&p, fees, exemptions); err != nil {
		return domain.FeePackage{}, err
	}
	return p, nil
}

func encodeFeePackage(pkg domain.FeePackage) ([]byte, []byte, error) {
	stored := make([]storedFee, 0, len(pkg.Fees))
	for _, fee := range pkg.Fees {
		tiers := make([]storedFeeTier, 0, len(fee.Tiers))
		for _, tier := range fee.Tiers {
			tiers = append(tiers, storedFeeTier(tier))
		}
		stored = append(stored, storedFee{
			Name: fee.Name, Asset: fee.Asset, Debit: encodeFeeAccount(fee.Debit), Credit: encodeFeeAccount(fee.Credit),
			Tiers: tiers, Minimum: fee.Minimum, Maximum: fee.Maximum,
		})
	}
	fees, err := json.Marshal(stored)
	if err != nil {
		return nil, nil, fmt.Errorf("postgres: encode fees: %w", err)
	}
	exemptions, err := json.Marshal(storedExemptions{
		AccountIDs:   nonNilIDs(pkg.Exemptions.AccountIDs),
		HolderIDs:    nonNilIDs(pkg.Exemptions.HolderIDs),
		FreePerMonth: pkg.Exemptions.FreePerMonth,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("postgres: encode exemptions: %w", err)
	}
	return fees, exemptions, nil
}

func decodeFeePackage(p *domain.FeePackage, rawFees, rawExemptions []byte) error {
	var stored []storedFee
	if err := json.Unmarshal(rawFees, &stored); err != nil {
		return fmt.Errorf("postgres: decode fees: %w", err)
	}
	var exemptions storedExemptions
	if err := json.Unmarshal(rawExemptions, &exemptions); err != nil {
		return fmt.Errorf("postgres: decode exemptions: %w", err)
	}
	p.Fees = make([]domain.Fee, 0, len(stored))
	for _, s := range stored {
		tiers := make([]domain.FeeTier, 0, len(s.Tiers))
		for _, tier := range s.Tiers {
			tiers = append(tiers, domain.FeeTier(tier))
		}
		p.Fees = append(p.Fees, domain.Fee{
			Name: s.Name, Asset: s.Asset, Debit: decodeFeeAccount(s.Debit), Credit: decodeFeeAccount(s.Credit),
			Tiers: tiers, Minimum: s.Minimum, Maximum: s.Maximum,
		})
	}
	p.Exemptions = domain.Exemptions{
		AccountIDs:   slices.Clip(exemptions.AccountIDs),
		HolderIDs:    slices.Clip(exemptions.HolderIDs),
		FreePerMonth: exemptions.FreePerMonth,
	}
	return nil
}

func encodeFeeAccount(account domain.FeeAccount) storedFeeAccount {
	stored := storedFeeAccount{AccountParam: account.AccountParam, BalanceKey: account.BalanceKey}
	if !account.AccountID.IsNil() {
		accountID := account.AccountID
		stored.AccountID = &accountID
	}
	return stored
}

func decodeFeeAccount(stored storedFeeAccount) domain.FeeAccount {
	account := domain.FeeAccount{AccountParam: stored.AccountParam, BalanceKey: stored.BalanceKey}
	if stored.AccountID != nil {
		account.AccountID = *stored.AccountID
	}
	return account
}

func nonNilIDs(values []ids.UUID) []ids.UUID {
	if values == nil {
		return []ids.UUID{}
	}
	return values
}
