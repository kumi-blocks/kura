package command

import (
	"context"
	"net/http"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/holders/domain"
	"github.com/kumi-blocks/kura/internal/idempotency"
)

var (
	createHolderOperation = idempotency.Operation{Name: "POST /v1/holders", HashVersion: "kura.create_holder.v1\n", Status: http.StatusCreated}
	updateHolderOperation = idempotency.Operation{Name: "PATCH /v1/holders/{holder_id}", HashVersion: "kura.update_holder.v1\n", Status: http.StatusOK}
)

// createHolderRequest has the document in full, which domain.Document hides from any encoder: without it two holders
// of the same name would be the same request.
type createHolderRequest struct {
	Document string
	Type     domain.HolderType
	Name     string
	Metadata map[string]string
}

// IdempotentHolderWrite is a holder write with an optional Idempotency-Key. The answer kept for the key is only the
// holder's id: personal data stays in the holders table alone, where erasing a holder erases it, and a replay answers
// the holder as it is now.
type IdempotentHolderWrite[In any] struct {
	store     idempotency.Store
	holders   domain.HolderRepository
	operation idempotency.Operation
	describe  func(In) any
	write     func(ctx context.Context, in In) (domain.Holder, error)
}

func NewIdempotentCreateHolder(store idempotency.Store, holders domain.HolderRepository, create *CreateHolder) *IdempotentHolderWrite[CreateHolderInput] {
	return &IdempotentHolderWrite[CreateHolderInput]{
		store: store, holders: holders, operation: createHolderOperation, write: create.Execute,
		describe: func(in CreateHolderInput) any {
			return createHolderRequest{Document: in.Document.Number(), Type: in.Type, Name: in.Name, Metadata: in.Metadata}
		},
	}
}

func NewIdempotentUpdateHolder(store idempotency.Store, holders domain.HolderRepository, update *UpdateHolder) *IdempotentHolderWrite[UpdateHolderInput] {
	return &IdempotentHolderWrite[UpdateHolderInput]{
		store: store, holders: holders, operation: updateHolderOperation, write: update.Execute,
		describe: func(in UpdateHolderInput) any { return in },
	}
}

func (uc *IdempotentHolderWrite[In]) Execute(ctx context.Context, idempotencyKey string, in In) (domain.Holder, bool, error) {
	if idempotencyKey == "" {
		holder, err := uc.write(ctx, in)
		return holder, false, err
	}
	key, err := idempotency.BuildKey(uc.operation.Name, uc.operation.HashVersion, idempotencyKey, uc.describe(in))
	if err != nil {
		return domain.Holder{}, false, err
	}
	var written domain.Holder
	id, replayed, err := idempotency.RunOnce(ctx, uc.store, key, uc.operation.Status, func(ctx context.Context) (ids.UUID, error) {
		var writeErr error
		written, writeErr = uc.write(ctx, in)
		return written.ID, writeErr
	})
	if err != nil {
		return domain.Holder{}, replayed, err
	}
	if !replayed {
		return written, false, nil
	}
	holder, err := uc.holders.ReadHolder(ctx, id)
	return holder, true, err
}
