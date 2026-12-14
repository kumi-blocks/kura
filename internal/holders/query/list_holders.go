package query

import (
	"context"

	"github.com/kumi-labs/kumi-core/go/page"

	"github.com/kumi-labs/core-kura/internal/holders/domain"
)

type ListHoldersInput struct {
	Filter  domain.HolderFilter
	Request page.Request
}

type ListHolders struct {
	holders domain.HolderRepository
}

func NewListHolders(holders domain.HolderRepository) *ListHolders {
	return &ListHolders{holders: holders}
}

func (uc *ListHolders) Execute(ctx context.Context, in ListHoldersInput) (result page.Page[domain.Holder], err error) {
	ctx, span := startHolderSpan(ctx, "list_holders")
	defer func() { endHolderSpan(span, err) }()

	items, err := uc.holders.ListHolders(ctx, in.Filter, in.Request)
	if err != nil {
		return page.Page[domain.Holder]{}, err
	}
	return page.Build(items, in.Request, cursorOfHolder), nil
}

func cursorOfHolder(item domain.Holder) page.Cursor {
	return page.Cursor{ID: item.ID}
}
