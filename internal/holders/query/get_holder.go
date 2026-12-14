package query

import (
	"context"

	"github.com/kumi-labs/kumi-core/go/ids"

	"github.com/kumi-labs/core-kura/internal/holders/domain"
)

type GetHolderInput struct {
	ID         ids.UUID
	MinVersion *int64
}

type GetHolder struct {
	holders domain.HolderRepository
}

func NewGetHolder(holders domain.HolderRepository) *GetHolder {
	return &GetHolder{holders: holders}
}

func (uc *GetHolder) Execute(ctx context.Context, in GetHolderInput) (result domain.Holder, err error) {
	ctx, span := startHolderSpan(ctx, "get_holder")
	defer func() { endHolderSpan(span, err) }()

	if result, err = uc.holders.GetHolder(ctx, in.ID); err != nil {
		return domain.Holder{}, err
	}
	return result, checkMinVersion(result.Version, in.MinVersion)
}
