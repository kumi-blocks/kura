package query

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/page"

	"github.com/kumi-blocks/kura/internal/projection/domain"
)

// readSnapshot answers a resource read by its id or code, holding it to min_version like every query.
func readSnapshot(ctx context.Context, useCase string, minVersion *int64, fetch func(context.Context) (domain.Snapshot, error)) (result domain.Snapshot, err error) {
	ctx, span := startQuerySpan(ctx, useCase)
	defer func() { endQuerySpan(span, err) }()

	if result, err = fetch(ctx); err != nil {
		return domain.Snapshot{}, explainMissing(err, minVersion)
	}
	return result, checkMinVersion(result.Version, minVersion)
}

func listSnapshots(ctx context.Context, useCase string, req page.Request, cursorOf func(domain.Snapshot) page.Cursor,
	fetch func(context.Context) ([]domain.Snapshot, error),
) (result page.Page[domain.Snapshot], err error) {
	ctx, span := startQuerySpan(ctx, useCase)
	defer func() { endQuerySpan(span, err) }()

	items, err := fetch(ctx)
	if err != nil {
		return page.Page[domain.Snapshot]{}, err
	}
	return page.Build(items, req, cursorOf), nil
}

func cursorOfID(item domain.Snapshot) page.Cursor {
	return page.Cursor{ID: item.ID}
}

func cursorOfKey(item domain.Snapshot) page.Cursor {
	return page.Cursor{Key: item.Key}
}
