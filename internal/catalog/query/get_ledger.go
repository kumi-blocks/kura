package query

import (
	"context"

	"github.com/kumi-labs/kumi-core/go/ids"

	"github.com/kumi-labs/core-kura/internal/catalog/domain"
)

type GetLedgerInput struct {
	ID         ids.UUID
	MinVersion *int64
}

type GetLedger struct {
	ledgers domain.LedgerRepository
}

func NewGetLedger(ledgers domain.LedgerRepository) *GetLedger {
	return &GetLedger{ledgers: ledgers}
}

func (uc *GetLedger) Execute(ctx context.Context, in GetLedgerInput) (result domain.Ledger, err error) {
	ctx, span := startCatalogSpan(ctx, "get_ledger")
	defer func() { endCatalogSpan(span, err) }()

	if result, err = uc.ledgers.GetLedger(ctx, in.ID); err != nil {
		return domain.Ledger{}, err
	}
	return result, checkMinVersion(result.Version, in.MinVersion)
}
