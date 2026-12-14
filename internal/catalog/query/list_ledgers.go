package query

import (
	"context"

	"github.com/kumi-labs/kumi-core/go/page"

	"github.com/kumi-labs/core-kura/internal/catalog/domain"
)

type ListLedgers struct {
	ledgers domain.LedgerRepository
}

func NewListLedgers(ledgers domain.LedgerRepository) *ListLedgers {
	return &ListLedgers{ledgers: ledgers}
}

func (uc *ListLedgers) Execute(ctx context.Context, req page.Request) (result page.Page[domain.Ledger], err error) {
	ctx, span := startCatalogSpan(ctx, "list_ledgers")
	defer func() { endCatalogSpan(span, err) }()

	items, err := uc.ledgers.ListLedgers(ctx, req)
	if err != nil {
		return page.Page[domain.Ledger]{}, err
	}
	return page.Build(items, req, cursorOfLedger), nil
}

func cursorOfLedger(item domain.Ledger) page.Cursor {
	return page.Cursor{ID: item.ID}
}
