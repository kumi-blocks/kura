package contractkit

import (
	"time"

	"github.com/google/uuid"

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/page"
)

func ToID(id ids.UUID) apitypes.Id {
	return uuid.UUID(id)
}

func FromID(id apitypes.Id) ids.UUID {
	return ids.UUID(id)
}

func ToPage(info page.Info) apitypes.Page {
	return apitypes.Page{HasMore: info.HasMore, NextCursor: info.NextCursor}
}

func ToMetadata(metadata map[string]string) *apitypes.Metadata {
	if len(metadata) == 0 {
		return nil
	}
	converted := apitypes.Metadata(metadata)
	return &converted
}

func ToTimestamp(t time.Time) time.Time {
	return t.UTC().Truncate(time.Millisecond)
}
