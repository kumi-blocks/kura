package query

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/projection/domain"
)

type GetHoldInput struct {
	ID         ids.UUID
	MinVersion *int64
}

type GetHold struct {
	readModel domain.ReadModel
}

func NewGetHold(readModel domain.ReadModel) *GetHold {
	return &GetHold{readModel: readModel}
}

func (uc *GetHold) Execute(ctx context.Context, in GetHoldInput) (result domain.Hold, err error) {
	ctx, span := startQuerySpan(ctx, "get_hold")
	defer func() { endQuerySpan(span, err) }()

	if result, err = uc.readModel.GetHold(ctx, in.ID); err != nil {
		return domain.Hold{}, explainMissing(err, in.MinVersion)
	}
	return result, checkMinVersion(result.Version, in.MinVersion)
}
