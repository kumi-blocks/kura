package contract

import (
	"github.com/kumi-blocks/kura/internal/apitypes"

	"github.com/kumi-blocks/kura/internal/holders/domain"
	"github.com/kumi-blocks/kura/internal/platform/contractkit"
)

func ToHolder(h domain.Holder) apitypes.Holder {
	return apitypes.Holder{
		Id:        contractkit.ToID(h.ID),
		Document:  h.Document.Number(),
		Type:      apitypes.HolderType(h.Type),
		Name:      h.Name,
		Status:    apitypes.HolderStatus(h.Status),
		Metadata:  contractkit.ToMetadata(h.Metadata),
		Version:   h.Version,
		CreatedAt: contractkit.ToTimestamp(h.CreatedAt),
	}
}
