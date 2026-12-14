package query

import (
	"context"
	"time"

	"github.com/kumi-labs/core-kura/internal/projection/domain"
)

type GetBalanceInput struct {
	Ref        domain.BalanceRef
	At         *time.Time
	MinVersion *int64
}

type GetBalance struct {
	readModel domain.ReadModel
}

func NewGetBalance(readModel domain.ReadModel) *GetBalance {
	return &GetBalance{readModel: readModel}
}

func (uc *GetBalance) Execute(ctx context.Context, in GetBalanceInput) (result domain.Balance, err error) {
	ctx, span := startQuerySpan(ctx, "get_balance")
	defer func() { endQuerySpan(span, err) }()

	if in.MinVersion != nil && in.At != nil {
		if err = checkProjected(ctx, uc.readModel, in.Ref, in.MinVersion); err != nil {
			return domain.Balance{}, err
		}
		in.MinVersion = nil
	}
	if result, err = uc.readModel.GetBalance(ctx, in.Ref, in.At); err != nil {
		return domain.Balance{}, explainMissing(err, in.MinVersion)
	}
	return result, checkMinVersion(result.Version, in.MinVersion)
}

func checkProjected(ctx context.Context, readModel domain.ReadModel, ref domain.BalanceRef, minVersion *int64) error {
	current, err := readModel.GetBalance(ctx, ref, nil)
	if err != nil {
		return explainMissing(err, minVersion)
	}
	return checkMinVersion(current.Version, minVersion)
}
