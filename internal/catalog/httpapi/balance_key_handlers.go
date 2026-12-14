package httpapi

import (
	"net/http"
	"strconv"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"

	"github.com/kumi-labs/core-kura/internal/catalog/command"
	"github.com/kumi-labs/core-kura/internal/catalog/contract"
	"github.com/kumi-labs/core-kura/internal/catalog/domain"

	"github.com/kumi-labs/core-kura/internal/platform/httpkit"
)

func (c *CatalogRoutes) setOverdraftLimit(w http.ResponseWriter, r *http.Request) error {
	accountID, err := httpkit.ReadPathID(r, "account_id")
	if err != nil {
		return err
	}
	asset, err := readPathAssetCode(r)
	if err != nil {
		return err
	}
	if err = httpkit.CheckIdempotencyKey(r); err != nil {
		return err
	}
	var problems httpkit.FieldErrors
	balanceKey := domain.DefaultBalanceKey
	if values := r.URL.Query(); values.Has("balance_key") {
		balanceKey = values.Get("balance_key")
		problems.CheckPattern("balance_key", balanceKey, httpkit.BalanceKeyPattern)
	}
	var body ledgerrest.SetOverdraftLimitRequest
	if err = httpkit.DecodeBody(w, r, &body); err != nil {
		return err
	}
	limit := readOverdraftLimit(&problems, body.OverdraftLimit)
	if err = problems.ToError(); err != nil {
		return err
	}
	balance, err := c.useCases.SetOverdraftLimit.Execute(r.Context(), command.SetOverdraftLimitInput{
		AccountID: accountID, Asset: asset, BalanceKey: balanceKey, OverdraftLimit: limit,
	})
	if err != nil {
		return err
	}
	return c.respond(r.Context(), w, http.StatusOK, contract.ToBalance(balance))
}

func readOverdraftLimit(problems *httpkit.FieldErrors, raw *string) *int64 {
	if raw == nil {
		return nil
	}
	if !overdraftLimitPattern.MatchString(*raw) {
		problems.Add("overdraft_limit", "must be a non-negative integer")
		return nil
	}
	limit, err := strconv.ParseInt(*raw, 10, 64)
	if err != nil {
		problems.Add("overdraft_limit", "must fit in a signed 64-bit integer")
		return nil
	}
	return &limit
}
