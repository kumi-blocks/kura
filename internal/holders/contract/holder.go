package contract

import (
	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"

	"github.com/kumi-labs/core-kura/internal/holders/domain"
	"github.com/kumi-labs/core-kura/internal/platform/contractkit"
)

func ToHolder(h domain.Holder) ledgerrest.Holder {
	return ledgerrest.Holder{
		Id:        contractkit.ToID(h.ID),
		Document:  h.Document.Number(),
		Type:      ledgerrest.HolderType(h.Type),
		Name:      h.Name,
		Status:    ledgerrest.HolderStatus(h.Status),
		Metadata:  contractkit.ToMetadata(h.Metadata),
		Version:   h.Version,
		CreatedAt: contractkit.ToTimestamp(h.CreatedAt),
	}
}
