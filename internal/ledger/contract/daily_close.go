package contract

import (
	"strconv"

	"github.com/kumi-blocks/kura/internal/apitypes"

	"github.com/kumi-blocks/kura/internal/ledger/closing"
	"github.com/kumi-blocks/kura/internal/platform/contractkit"
)

// DailyCloseCompleted is the payload of kura.daily_close.completed.v1: the close and how many balances events came before it.
type DailyCloseCompleted struct {
	apitypes.DailyClose
	Parts int `json:"parts"`
}

// DailyCloseBalances is the payload of kura.daily_close.balances.v1: one part of the balances of a close.
type DailyCloseBalances struct {
	LedgerID apitypes.ID                  `json:"ledger_id"`
	Day      apitypes.Date                `json:"day"`
	Part     int                          `json:"part"`
	Parts    int                          `json:"parts"`
	Balances []apitypes.DailyCloseBalance `json:"balances"`
}

func ToDailyClose(r closing.Report) apitypes.DailyClose {
	out := apitypes.DailyClose{
		LedgerID:          contractkit.ToID(r.LedgerID),
		Day:               apitypes.Date{Time: r.Day},
		Timezone:          r.Timezone,
		StartsAt:          contractkit.ToTimestamp(r.StartsAt),
		EndsAt:            contractkit.ToTimestamp(r.EndsAt),
		Status:            apitypes.DailyCloseStatus(r.Status),
		TransactionsCount: r.TransactionsCount,
		OperationsCount:   r.OperationsCount,
		BalancesCount:     int64(len(r.Balances)),
		Assets:            make([]apitypes.DailyCloseAsset, 0, len(r.Assets)),
		Discrepancies:     make([]apitypes.DailyCloseDiscrepancy, 0, len(r.Discrepancies)),
		ClosedAt:          contractkit.ToTimestamp(r.ClosedAt),
	}
	for _, a := range r.Assets {
		out.Assets = append(out.Assets, apitypes.DailyCloseAsset{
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

func toDailyCloseDiscrepancy(d closing.Discrepancy) apitypes.DailyCloseDiscrepancy {
	out := apitypes.DailyCloseDiscrepancy{Check: apitypes.DailyCloseCheck(d.Check), Expected: d.Expected, Actual: d.Actual}
	if d.Asset != "" {
		asset := string(d.Asset)
		out.Asset = &asset
	}
	if d.Ref != nil {
		accountID := contractkit.ToID(d.Ref.AccountID)
		key := d.Ref.Key
		out.AccountID, out.BalanceKey = &accountID, &key
	}
	if d.Detail != "" {
		detail := d.Detail
		out.Detail = &detail
	}
	return out
}

func ToDailyCloseBalance(b closing.BalanceClose) apitypes.DailyCloseBalance {
	return apitypes.DailyCloseBalance{
		AccountID:       contractkit.ToID(b.Ref.AccountID),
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
			LedgerID: contractkit.ToID(r.LedgerID), Day: apitypes.Date{Time: r.Day}, Part: i + 1, Parts: parts,
			Balances: make([]apitypes.DailyCloseBalance, 0, len(chunk)),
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
