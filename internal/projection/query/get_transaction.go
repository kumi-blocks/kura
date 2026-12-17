package query

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/projection/domain"
)

type GetTransactionInput struct {
	ID         ids.UUID
	MinVersion *int64
}

type GetTransaction struct {
	readModel domain.ReadModel
}

func NewGetTransaction(readModel domain.ReadModel) *GetTransaction {
	return &GetTransaction{readModel: readModel}
}

func (uc *GetTransaction) Execute(ctx context.Context, in GetTransactionInput) (result domain.Transaction, err error) {
	ctx, span := startQuerySpan(ctx, "get_transaction")
	defer func() { endQuerySpan(span, err) }()

	if result, err = uc.readModel.GetTransaction(ctx, in.ID); err != nil {
		return domain.Transaction{}, explainMissing(err, in.MinVersion)
	}
	return result, checkMinVersion(result.Version, in.MinVersion)
}
