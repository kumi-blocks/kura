package contractkit

import (
	"time"

	"github.com/google/uuid"
	ledgerrest "github.com/kumi-blocks/kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/page"
)

func ToID(id ids.UUID) ledgerrest.Id {
	return uuid.UUID(id)
}

func FromID(id ledgerrest.Id) ids.UUID {
	return ids.UUID(id)
}

func ToPage(info page.Info) ledgerrest.Page {
	return ledgerrest.Page{HasMore: info.HasMore, NextCursor: info.NextCursor}
}

func ToMetadata(metadata map[string]string) *ledgerrest.Metadata {
	if len(metadata) == 0 {
		return nil
	}
	converted := ledgerrest.Metadata(metadata)
	return &converted
}

func ToTimestamp(t time.Time) time.Time {
	return t.UTC().Truncate(time.Millisecond)
}
