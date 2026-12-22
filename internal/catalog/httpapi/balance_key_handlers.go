package httpapi

import (
	"context"
	"strconv"

	"github.com/kumi-blocks/kura/internal/catalog/command"
	"github.com/kumi-blocks/kura/internal/catalog/contract"
	"github.com/kumi-blocks/kura/internal/catalog/domain"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

func (c *CatalogRoutes) setOverdraftLimit(ctx context.Context, in *setOverdraftLimitInput) (*balanceOutput, error) {
	balanceKey := domain.DefaultBalanceKey
	if in.BalanceKey != "" {
		balanceKey = in.BalanceKey
	}
	var problems httpkit.FieldErrors
	limit := readOverdraftLimit(&problems, in.Body.OverdraftLimit)
	if err := problems.ToError(); err != nil {
		return nil, err
	}
	balance, replayed, err := c.useCases.SetOverdraftLimit.Execute(ctx, in.IdempotencyKey, command.SetOverdraftLimitInput{
		AccountID: in.AccountID, Asset: in.Asset, BalanceKey: balanceKey, OverdraftLimit: limit,
	})
	if err != nil {
		return nil, httpkit.MarkReplayedError(err, replayed)
	}
	return &balanceOutput{IdempotentReplayed: httpkit.MarkReplayed(replayed), Body: contract.ToBalance(balance)}, nil
}

// readOverdraftLimit takes the limit the schema already checked as a non-negative integer string; it only has to fit
// a signed 64-bit integer.
func readOverdraftLimit(problems *httpkit.FieldErrors, raw *string) *int64 {
	if raw == nil {
		return nil
	}
	limit, err := strconv.ParseInt(*raw, 10, 64)
	if err != nil {
		problems.Add("body.overdraft_limit", "must fit in a signed 64-bit integer")
		return nil
	}
	return &limit
}
