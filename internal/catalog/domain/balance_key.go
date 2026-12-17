package domain

import (
	"context"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

const (
	AggregateBalanceKey = "balance_key"
	DefaultBalanceKey   = "default"
)

type BalanceKey struct {
	ID             ids.UUID
	AccountID      ids.UUID
	Asset          string
	Key            string
	OverdraftLimit *int64
	Version        int64
	UpdatedAt      time.Time
}

type BalanceSnapshot struct {
	AccountID      ids.UUID
	Asset          string
	Key            string
	Posted         int64
	OnHold         int64
	OverdraftLimit *int64
	Version        int64
	UpdatedAt      time.Time
}

func (b BalanceSnapshot) Available() int64 {
	return b.Posted - b.OnHold
}

type BalanceKeyRepository interface {
	SaveBalanceKey(ctx context.Context, key BalanceKey) (BalanceKey, bool, error)
	ReadBalanceSnapshot(ctx context.Context, key BalanceKey) (BalanceSnapshot, error)
}
