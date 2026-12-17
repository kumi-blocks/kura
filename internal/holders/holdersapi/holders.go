package holdersapi

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/holders/domain"
)

var ErrUnknownHolder = domain.ErrUnknownHolder

// Registry answers whether a holder exists in the tenant of ctx. A missing holder is a not found error.
type Registry interface {
	CheckHolderExists(ctx context.Context, id ids.UUID) error
}
