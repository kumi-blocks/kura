package contract

import (
	"strconv"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/kumi-labs/core-kura/internal/ledger/closing"
	"github.com/kumi-labs/core-kura/internal/platform/contractkit"
)

// DailyCloseCompleted is the payload of kura.daily_close.completed.v1: the close and how many balances events came before it.
type DailyCloseCompleted struct {
	ledgerrest.DailyClose
	Parts int `json:"parts"`
}

// DailyCloseBalances is the payload of kura.daily_close.balances.v1: one part of the balances of a close.
type DailyCloseBalances struct {
	LedgerID ledgerrest.Id                  `json:"ledger_id"`
	Day      openapi_types.Date             `json:"day"`
	Part     int                            `json:"part"`
	Parts    int                            `json:"parts"`
	Balances []ledgerrest.DailyCloseBalance `json:"balances"`
}

func ToDailyClose(r closing.Report) ledgerrest.DailyClose {
	out := ledgerrest.DailyClose{
		LedgerId:          contractkit.ToID(r.LedgerID),
		Day:               openapi_types.Date{Time: r.Day},
		Timezone:          r.Timezone,
		StartsAt:          contractkit.ToTimestamp(r.StartsAt),
		EndsAt:            contractkit.ToTimestamp(r.EndsAt),
		Status:            ledgerrest.DailyCloseStatus(r.Status),
		TransactionsCount: r.TransactionsCount,
		OperationsCount:   r.OperationsCount,
		BalancesCount:     int64(len(r.Balances)),
		Assets:            make([]ledgerrest.DailyCloseAsset, 0, len(r.Assets)),
		Discrepancies:     make([]ledgerrest.DailyCloseDiscrepancy, 0, len(r.Discrepancies)),
		ClosedAt:          contractkit.ToTimestamp(r.ClosedAt),
	}
	for _, a := range r.Assets {
		out.Assets = append(out.Assets, ledgerrest.DailyCloseAsset{
			Asset:        string(a.Asset),
			Debits:       formatAmount(a.Debits),
			Credits:      formatAmount(a.Credits),
			NotedDebits:  formatAmount(a.NotedDebits),
			NotedCredits: formatAmount(a.NotedCredits),
			EntriesCount: a.EntriesCount,
		})
	}
	for _, d := range r.Discrepancies {
		out.Discrepancies = append(out.Discrepancies, toDailyCloseDiscrepancy(d))
	}
	return out
}

func toDailyCloseDiscrepancy(d closing.Discrepancy) ledgerrest.DailyCloseDiscrepancy {
	out := ledgerrest.DailyCloseDiscrepancy{Check: ledgerrest.DailyCloseCheck(d.Check), Expected: d.Expected, Actual: d.Actual}
	if d.Asset != "" {
		asset := string(d.Asset)
		out.Asset = &asset
	}
	if d.Ref != nil {
		accountID := contractkit.ToID(d.Ref.AccountID)
		key := d.Ref.Key
		out.AccountId, out.BalanceKey = &accountID, &key
	}
	if d.Detail != "" {
		detail := d.Detail
		out.Detail = &detail
	}
	return out
}

func ToDailyCloseBalance(b closing.BalanceClose) ledgerrest.DailyCloseBalance {
	return ledgerrest.DailyCloseBalance{
		AccountId:       contractkit.ToID(b.Ref.AccountID),
		Asset:           string(b.Ref.Asset),
		BalanceKey:      b.Ref.Key,
		OpeningPosted:   formatAmount(b.OpeningPosted),
		OpeningOnHold:   formatAmount(b.OpeningOnHold),
		ClosingPosted:   formatAmount(b.ClosingPosted),
		ClosingOnHold:   formatAmount(b.ClosingOnHold),
		Debits:          formatAmount(b.Debits),
		Credits:         formatAmount(b.Credits),
		FirstVersion:    b.FirstVersion,
		LastVersion:     b.LastVersion,
		OperationsCount: b.OperationsCount,
	}
}

// ToDailyCloseBalanceParts splits the balances of a close into parts of at most size balances each.
func ToDailyCloseBalanceParts(r closing.Report, size int) []DailyCloseBalances {
	parts := (len(r.Balances) + size - 1) / size
	out := make([]DailyCloseBalances, 0, parts)
	for i := range parts {
		chunk := r.Balances[i*size : min((i+1)*size, len(r.Balances))]
		part := DailyCloseBalances{
			LedgerID: contractkit.ToID(r.LedgerID), Day: openapi_types.Date{Time: r.Day}, Part: i + 1, Parts: parts,
			Balances: make([]ledgerrest.DailyCloseBalance, 0, len(chunk)),
		}
		for _, b := range chunk {
			part.Balances = append(part.Balances, ToDailyCloseBalance(b))
		}
		out = append(out, part)
	}
	return out
}

func formatAmount(amount int64) string {
	return strconv.FormatInt(amount, 10)
}
