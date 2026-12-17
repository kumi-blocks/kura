package contract

import (
	"strconv"

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/catalog/domain"
	"github.com/kumi-blocks/kura/internal/platform/contractkit"
)

func ToLedger(l domain.Ledger) apitypes.Ledger {
	timezone := l.Timezone
	return apitypes.Ledger{
		Id:        contractkit.ToID(l.ID),
		Name:      l.Name,
		Timezone:  &timezone,
		Metadata:  contractkit.ToMetadata(l.Metadata),
		Version:   l.Version,
		CreatedAt: contractkit.ToTimestamp(l.CreatedAt),
	}
}

func ToAsset(a domain.Asset) apitypes.Asset {
	return apitypes.Asset{
		Id:        contractkit.ToID(a.ID),
		Code:      a.Code,
		Name:      a.Name,
		Scale:     a.Scale,
		Metadata:  contractkit.ToMetadata(a.Metadata),
		Version:   a.Version,
		CreatedAt: contractkit.ToTimestamp(a.CreatedAt),
	}
}

func ToAccount(a domain.Account) apitypes.Account {
	return apitypes.Account{
		Id:             contractkit.ToID(a.ID),
		LedgerId:       contractkit.ToID(a.LedgerID),
		HolderId:       toOptionalID(a.HolderID),
		ExternalId:     a.ExternalID,
		Alias:          a.Alias,
		Name:           a.Name,
		NormalSide:     apitypes.NormalSide(a.NormalSide),
		Status:         apitypes.AccountStatus(a.Status),
		AllowOverdraft: a.AllowOverdraft,
		Metadata:       contractkit.ToMetadata(a.Metadata),
		Version:        a.Version,
		CreatedAt:      contractkit.ToTimestamp(a.CreatedAt),
	}
}

func ToBalance(b domain.BalanceSnapshot) apitypes.Balance {
	balance := apitypes.Balance{
		AccountId:  contractkit.ToID(b.AccountID),
		Asset:      b.Asset,
		BalanceKey: b.Key,
		Posted:     strconv.FormatInt(b.Posted, 10),
		OnHold:     strconv.FormatInt(b.OnHold, 10),
		Available:  strconv.FormatInt(b.Available(), 10),
		Version:    b.Version,
		UpdatedAt:  contractkit.ToTimestamp(b.UpdatedAt),
	}
	if b.OverdraftLimit != nil {
		limit := strconv.FormatInt(*b.OverdraftLimit, 10)
		balance.OverdraftLimit = &limit
	}
	return balance
}

func toOptionalID(id *ids.UUID) *apitypes.Id {
	if id == nil {
		return nil
	}
	converted := contractkit.ToID(*id)
	return &converted
}
