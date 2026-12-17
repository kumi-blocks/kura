package query

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/page"

	"github.com/kumi-blocks/kura/internal/projection/domain"
)

type GetLedgerInput struct {
	ID         ids.UUID
	MinVersion *int64
}

type GetLedger struct {
	readModel domain.CatalogReadModel
}

func NewGetLedger(readModel domain.CatalogReadModel) *GetLedger {
	return &GetLedger{readModel: readModel}
}

func (uc *GetLedger) Execute(ctx context.Context, in GetLedgerInput) (domain.Snapshot, error) {
	return readSnapshot(ctx, "get_ledger", in.MinVersion, func(ctx context.Context) (domain.Snapshot, error) {
		return uc.readModel.GetLedger(ctx, in.ID)
	})
}

type ListLedgers struct {
	readModel domain.CatalogReadModel
}

func NewListLedgers(readModel domain.CatalogReadModel) *ListLedgers {
	return &ListLedgers{readModel: readModel}
}

func (uc *ListLedgers) Execute(ctx context.Context, req page.Request) (page.Page[domain.Snapshot], error) {
	return listSnapshots(ctx, "list_ledgers", req, cursorOfID, func(ctx context.Context) ([]domain.Snapshot, error) {
		return uc.readModel.ListLedgers(ctx, req)
	})
}
