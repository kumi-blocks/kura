package command

import (
	"context"
	"net/http"

	"github.com/kumi-blocks/kura/internal/idempotency"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"go.opentelemetry.io/otel"
)

const (
	ReverseTransactionOperation = "POST /v1/transactions/{transaction_id}/reversal"
	reverseTransactionHash      = "kura.reverse_transaction.v1\n"
)

type ReverseTransactionInput struct {
	IdempotencyKey string
	Request        domain.ReversalRequest
}

type ReverseTransaction struct {
	store  domain.PostingStore
	keeper bookkeeper
}

func NewReverseTransaction(store domain.PostingStore, c clock.Clock) *ReverseTransaction {
	return &ReverseTransaction{store: store, keeper: newBookkeeper(c)}
}

func (uc *ReverseTransaction) Execute(ctx context.Context, in ReverseTransactionInput) (out CreateTransactionOutput, err error) {
	ctx, span := otel.Tracer(instrumentationName).Start(ctx, "command.reverse_transaction")
	defer func() { recordOutcome(span, err) }()

	key, err := idempotency.BuildKey(ReverseTransactionOperation, reverseTransactionHash, in.IdempotencyKey, in.Request)
	if err != nil {
		return CreateTransactionOutput{}, err
	}
	transaction, replayed, err := runIdempotent(ctx, uc.store, key, http.StatusCreated,
		func(ctx context.Context, tx domain.PostingTx) (domain.Transaction, error, error) {
			reversal, reverseErr := uc.reverse(ctx, tx, in.Request)
			return reversal, nil, reverseErr
		})
	return CreateTransactionOutput{Transaction: transaction, Replayed: replayed}, err
}

func (uc *ReverseTransaction) reverse(ctx context.Context, tx domain.PostingTx, req domain.ReversalRequest) (domain.Transaction, error) {
	if err := tx.LockReversal(ctx, req.TransactionID); err != nil {
		return domain.Transaction{}, err
	}
	original, err := tx.LoadTransaction(ctx, req.TransactionID)
	if err != nil {
		return domain.Transaction{}, err
	}
	if err = original.CheckReversible(); err != nil {
		return domain.Transaction{}, err
	}
	posting, err := original.BuildReversal(req)
	if err != nil {
		return domain.Transaction{}, err
	}
	reversal, _, err := uc.keeper.post(ctx, tx, postingDraft{
		posting:    posting,
		kind:       domain.TransactionTypeReversal,
		reversalOf: original.ID,
	})
	if err != nil {
		return domain.Transaction{}, err
	}
	if err = tx.PublishTransactionReversed(ctx, original.MarkReversed(reversal)); err != nil {
		return domain.Transaction{}, err
	}
	return reversal, nil
}
