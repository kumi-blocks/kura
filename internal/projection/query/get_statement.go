package query

import (
	"context"
	"strconv"

	"github.com/kumi-blocks/libs/kumi-core/go/page"

	"github.com/kumi-blocks/kura/internal/projection/domain"
)

type GetStatementInput struct {
	Filter     domain.StatementFilter
	MinVersion *int64
	Request    page.Request
}

type GetStatement struct {
	readModel domain.ReadModel
}

func NewGetStatement(readModel domain.ReadModel) *GetStatement {
	return &GetStatement{readModel: readModel}
}

func (uc *GetStatement) Execute(ctx context.Context, in GetStatementInput) (result page.Page[domain.StatementEntry], err error) {
	ctx, span := startQuerySpan(ctx, "get_statement")
	defer func() { endQuerySpan(span, err) }()

	if err = checkProjected(ctx, uc.readModel, in.Filter.BalanceRef, in.MinVersion); err != nil {
		return page.Page[domain.StatementEntry]{}, err
	}
	items, err := uc.readModel.ListStatement(ctx, in.Filter, in.Request)
	if err != nil {
		return page.Page[domain.StatementEntry]{}, err
	}
	return page.Build(items, in.Request, cursorOfStatementEntry), nil
}

func cursorOfStatementEntry(item domain.StatementEntry) page.Cursor {
	return page.Cursor{Key: strconv.FormatInt(item.Version, 10), ID: item.EntryID}
}
