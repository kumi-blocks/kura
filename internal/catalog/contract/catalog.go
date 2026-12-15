package contract

import (
	"strconv"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-labs/kumi-core/go/ids"

	"github.com/kumi-labs/core-kura/internal/catalog/domain"
	"github.com/kumi-labs/core-kura/internal/platform/contractkit"
)

func ToLedger(l domain.Ledger) ledgerrest.Ledger {
	timezone := l.Timezone
	return ledgerrest.Ledger{
		Id:        contractkit.ToID(l.ID),
		Name:      l.Name,
		Timezone:  &timezone,
		Metadata:  contractkit.ToMetadata(l.Metadata),
		Version:   l.Version,
		CreatedAt: contractkit.ToTimestamp(l.CreatedAt),
	}
}

func ToAsset(a domain.Asset) ledgerrest.Asset {
	return ledgerrest.Asset{
		Id:        contractkit.ToID(a.ID),
		Code:      a.Code,
		Name:      a.Name,
		Scale:     a.Scale,
		Metadata:  contractkit.ToMetadata(a.Metadata),
		Version:   a.Version,
		CreatedAt: contractkit.ToTimestamp(a.CreatedAt),
	}
}

func ToAccount(a domain.Account) ledgerrest.Account {
	return ledgerrest.Account{
		Id:             contractkit.ToID(a.ID),
		LedgerId:       contractkit.ToID(a.LedgerID),
		HolderId:       toOptionalID(a.HolderID),
		ExternalId:     a.ExternalID,
		Alias:          a.Alias,
		Name:           a.Name,
		NormalSide:     ledgerrest.NormalSide(a.NormalSide),
		Status:         ledgerrest.AccountStatus(a.Status),
		AllowOverdraft: a.AllowOverdraft,
		Metadata:       contractkit.ToMetadata(a.Metadata),
		Version:        a.Version,
		CreatedAt:      contractkit.ToTimestamp(a.CreatedAt),
	}
}

func ToBalance(b domain.BalanceSnapshot) ledgerrest.Balance {
	balance := ledgerrest.Balance{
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

func toOptionalID(id *ids.UUID) *ledgerrest.Id {
	if id == nil {
		return nil
	}
	converted := contractkit.ToID(*id)
	return &converted
}
