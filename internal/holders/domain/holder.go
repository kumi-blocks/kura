package domain

import (
	"context"
	"time"

	"github.com/kumi-labs/kumi-core/go/ids"
	"github.com/kumi-labs/kumi-core/go/page"
)

const AggregateHolder = "holder"

type HolderType string

const (
	HolderTypeIndividual HolderType = "individual"
	HolderTypeCompany    HolderType = "company"
)

type HolderStatus string

const (
	HolderStatusActive   HolderStatus = "active"
	HolderStatusInactive HolderStatus = "inactive"
)

type Holder struct {
	ID        ids.UUID
	Document  Document
	Type      HolderType
	Name      string
	Status    HolderStatus
	Metadata  map[string]string
	Version   int64
	CreatedAt time.Time
}

type HolderFilter struct {
	Type   *HolderType
	Status *HolderStatus
}

type HolderChanges struct {
	Name     *string
	Status   *HolderStatus
	Metadata map[string]string
}

type HolderRepository interface {
	CreateHolder(ctx context.Context, holder Holder) (Holder, error)
	GetHolder(ctx context.Context, id ids.UUID) (Holder, error)
	LockHolder(ctx context.Context, id ids.UUID) (Holder, error)
	ListHolders(ctx context.Context, filter HolderFilter, req page.Request) ([]Holder, error)
	UpdateHolder(ctx context.Context, holder Holder) (Holder, error)
}

func (h Holder) ApplyChanges(changes HolderChanges) (Holder, bool) {
	updated := h
	if changes.Name != nil {
		updated.Name = *changes.Name
	}
	if changes.Status != nil {
		updated.Status = *changes.Status
	}
	if changes.Metadata != nil {
		updated.Metadata = changes.Metadata
	}
	return updated, !updated.equals(h)
}

func (h Holder) equals(other Holder) bool {
	if h.Name != other.Name || h.Status != other.Status || len(h.Metadata) != len(other.Metadata) {
		return false
	}
	for key, value := range h.Metadata {
		if other.Metadata[key] != value {
			return false
		}
	}
	return true
}
