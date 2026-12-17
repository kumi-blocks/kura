package query

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/page"

	"github.com/kumi-blocks/kura/internal/projection/domain"
)

type ListHoldsInput struct {
	Filter  domain.HoldFilter
	Request page.Request
}

type ListHolds struct {
	readModel domain.ReadModel
}

func NewListHolds(readModel domain.ReadModel) *ListHolds {
	return &ListHolds{readModel: readModel}
}

func (uc *ListHolds) Execute(ctx context.Context, in ListHoldsInput) (result page.Page[domain.Hold], err error) {
	ctx, span := startQuerySpan(ctx, "list_holds")
	defer func() { endQuerySpan(span, err) }()

	items, err := uc.readModel.ListHolds(ctx, in.Filter, in.Request)
	if err != nil {
		return page.Page[domain.Hold]{}, err
	}
	return page.Build(items, in.Request, cursorOfHold), nil
}

func cursorOfHold(item domain.Hold) page.Cursor {
	return page.Cursor{ID: item.ID}
}
