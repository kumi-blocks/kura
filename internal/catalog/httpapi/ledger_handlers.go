package httpapi

import (
	"context"

	"github.com/kumi-blocks/kura/internal/catalog/command"
	"github.com/kumi-blocks/kura/internal/catalog/contract"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

func (c *CatalogRoutes) createLedger(ctx context.Context, in *createLedgerInput) (*ledgerOutput, error) {
	var problems httpkit.FieldErrors
	checkTimezone(&problems, in.Body.Timezone)
	if err := problems.ToError(); err != nil {
		return nil, err
	}
	ledger, replayed, err := c.useCases.CreateLedger.Execute(ctx, in.IdempotencyKey, command.CreateLedgerInput{
		Name: in.Body.Name, Timezone: readOptionalString(in.Body.Timezone), Metadata: readMetadata(in.Body.Metadata),
	})
	if err != nil {
		return nil, httpkit.MarkReplayedError(err, replayed)
	}
	return &ledgerOutput{IdempotentReplayed: httpkit.MarkReplayed(replayed), Body: contract.ToLedger(ledger)}, nil
}
