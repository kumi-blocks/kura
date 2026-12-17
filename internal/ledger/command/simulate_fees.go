package command

import (
	"context"

	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"go.opentelemetry.io/otel"
)

type SimulateFeesInput struct {
	Posting domain.Posting
}

// SimulateFees builds the legs of a posting by route, fees included, through the same
// preparePosting the posting uses, and writes nothing.
type SimulateFees struct {
	store  domain.PostingStore
	keeper bookkeeper
}

func NewSimulateFees(store domain.PostingStore, c clock.Clock) *SimulateFees {
	return &SimulateFees{store: store, keeper: newBookkeeper(c)}
}

func (uc *SimulateFees) Execute(ctx context.Context, in SimulateFeesInput) (out domain.Posting, err error) {
	ctx, span := otel.Tracer(instrumentationName).Start(ctx, "command.simulate_fees")
	defer func() { recordOutcome(span, err) }()

	err = uc.store.RunInTx(ctx, func(ctx context.Context, tx domain.PostingTx) error {
		posting, _, prepareErr := uc.keeper.preparePosting(ctx, tx, in.Posting, assessFees)
		out = posting
		return prepareErr
	})
	return out, err
}
