//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/legacy"

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	testkit "github.com/kumi-blocks/libs/kumi-testkit/go"
)

const contractPath = "../../api/openapi/kura.v1.yaml"

type conformance struct {
	t       *testing.T
	doc     *openapi3.T
	client  *kuraClient
	router  routers.Router
	covered map[string]map[bool]bool
}

func newConformance(t *testing.T) *conformance {
	t.Helper()
	client := newKuraClient(t, startKura(t))
	loader := openapi3.NewLoader()
	doc, err := loader.LoadFromFile(contractPath)
	if err != nil {
		t.Fatal(err)
	}
	doc.Servers = openapi3.Servers{{URL: client.baseURL}}
	router, err := legacy.NewRouter(doc)
	if err != nil {
		t.Fatal(err)
	}
	return &conformance{t: t, doc: doc, client: client, router: router, covered: make(map[string]map[bool]bool)}
}

// call sends one request and fails the test unless the response, status included, is the one the contract documents.
func (c *conformance) call(method, path string, body any, headers ...string) kuraResponse {
	c.t.Helper()
	req, raw := c.buildRequest(method, path, body, headers...)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	validationReq, _ := c.buildRequest(method, path, raw, headers...)
	route, pathParams, err := c.router.FindRoute(validationReq)
	if err != nil {
		c.t.Fatalf("%s %s is not in the contract: %v", method, path, err)
	}
	input := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: &openapi3filter.RequestValidationInput{Request: validationReq, PathParams: pathParams, Route: route},
		Status:                 resp.StatusCode,
		Header:                 resp.Header,
		Options:                &openapi3filter.Options{IncludeResponseStatus: true, MultiError: true},
	}
	input.SetBodyBytes(respBody)
	if err := openapi3filter.ValidateResponse(context.Background(), input); err != nil {
		c.t.Errorf("%s %s answered %d outside the contract: %v\n%s", method, path, resp.StatusCode, err, respBody)
	}
	operation := route.Operation.OperationID
	if c.covered[operation] == nil {
		c.covered[operation] = make(map[bool]bool)
	}
	c.covered[operation][resp.StatusCode < http.StatusBadRequest] = true
	return kuraResponse{status: resp.StatusCode, body: respBody, headers: resp.Header}
}

func (c *conformance) buildRequest(method, path string, body any, headers ...string) (*http.Request, []byte) {
	c.t.Helper()
	var raw []byte
	switch b := body.(type) {
	case nil:
	case string:
		raw = []byte(b)
	case []byte:
		raw = b
	default:
		encoded, err := json.Marshal(b)
		if err != nil {
			c.t.Fatal(err)
		}
		raw = encoded
	}
	req, err := http.NewRequest(method, c.client.baseURL+path, bytes.NewReader(raw))
	if err != nil {
		c.t.Fatal(err)
	}
	setToken(req, c.client.tenant)
	if raw != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	return req, raw
}

func (c *conformance) expect(response kuraResponse, status int, dst any) {
	c.t.Helper()
	c.client.expect(response, status, dst)
}

// awaitProjected waits until the query surface serves path, which a write has just created or changed.
func (c *conformance) awaitProjected(path string) {
	c.t.Helper()
	testkit.WaitFor(c.t, "the projection of "+path, func() bool {
		return c.client.send(http.MethodGet, path, nil).status == http.StatusOK
	})
}

func withKey() []string {
	return []string{"Idempotency-Key", ids.NewV7().String()}
}

func TestEveryContractOperationAnswersWhatTheContractDocuments(t *testing.T) {
	c := newConformance(t)
	unknown := ids.NewV7().String()

	ledger, holder := c.checkLedgersAndHolders(unknown)
	source, destination := c.checkAccountsAndAssets(ledger, holder, unknown)
	c.checkRoutesAndFees(ledger, source, destination)
	transaction, hold := c.checkPostingsAndHolds(ledger, source, destination, unknown)
	c.checkQueries(transaction, destination, unknown)
	c.checkHoldQueries(hold, source, unknown)
	c.checkScheduledTransactions(ledger, source, destination, unknown)
	c.checkDailyCloses()
	c.checkLicense()

	c.assertEveryOperationCovered()
}

func (c *conformance) checkLedgersAndHolders(unknown string) (apitypes.Ledger, apitypes.Holder) {
	c.t.Helper()
	var ledger apitypes.Ledger
	c.expect(c.call(http.MethodPost, "/kura/v1/ledgers", map[string]any{"name": "conformance-" + ids.NewV7().String()}), http.StatusCreated, &ledger)
	c.expect(c.call(http.MethodPost, "/kura/v1/ledgers", map[string]any{}), http.StatusBadRequest, nil)
	c.awaitProjected("/kura/v1/ledgers/" + ledger.ID.String())
	c.expect(c.call(http.MethodGet, "/kura/v1/ledgers?limit=1", nil), http.StatusOK, nil)
	c.expect(c.call(http.MethodGet, "/kura/v1/ledgers?limit=0", nil), http.StatusBadRequest, nil)
	c.expect(c.call(http.MethodGet, "/kura/v1/ledgers/"+ledger.ID.String(), nil), http.StatusOK, nil)
	c.expect(c.call(http.MethodGet, "/kura/v1/ledgers/not-a-uuid", nil), http.StatusBadRequest, nil)

	var holder apitypes.Holder
	c.expect(c.call(http.MethodPost, "/kura/v1/holders", map[string]any{"document": buildCPF(), "type": "individual", "name": "Conformance"}), http.StatusCreated, &holder)
	c.expect(c.call(http.MethodPost, "/kura/v1/holders", map[string]any{"document": "1", "type": "individual", "name": "Conformance"}), http.StatusBadRequest, nil)
	c.awaitProjected("/kura/v1/holders/" + holder.ID.String())
	c.expect(c.call(http.MethodGet, "/kura/v1/holders?type=individual", nil), http.StatusOK, nil)
	c.expect(c.call(http.MethodGet, "/kura/v1/holders?type=robot", nil), http.StatusBadRequest, nil)
	c.expect(c.call(http.MethodGet, "/kura/v1/holders/"+holder.ID.String(), nil), http.StatusOK, nil)
	c.expect(c.call(http.MethodGet, "/kura/v1/holders/"+unknown, nil), http.StatusNotFound, nil)
	c.expect(c.call(http.MethodPatch, "/kura/v1/holders/"+holder.ID.String(), map[string]any{"name": "Renamed"}), http.StatusOK, nil)
	c.expect(c.call(http.MethodPatch, "/kura/v1/holders/"+holder.ID.String(), map[string]any{}), http.StatusBadRequest, nil)
	return ledger, holder
}

func (c *conformance) checkAccountsAndAssets(ledger apitypes.Ledger, holder apitypes.Holder, unknown string) (source, destination apitypes.Account) {
	c.t.Helper()
	asset := "C" + strings.ToUpper(strings.ReplaceAll(ids.NewV7().String(), "-", "")[20:32])
	c.expect(c.call(http.MethodPost, "/kura/v1/assets", map[string]any{"code": asset, "name": asset, "scale": 2}), http.StatusCreated, nil)
	c.expect(c.call(http.MethodPost, "/kura/v1/assets", map[string]any{"code": "lower", "name": "x", "scale": 2}), http.StatusBadRequest, nil)
	if response := c.call(http.MethodPost, "/kura/v1/assets", map[string]any{"code": "BRL", "name": "Real", "scale": 2}); response.status != http.StatusCreated && response.status != http.StatusConflict {
		c.t.Fatalf("BRL: %d %s", response.status, response.body)
	}
	c.awaitProjected("/kura/v1/assets/" + asset)
	c.expect(c.call(http.MethodGet, "/kura/v1/assets", nil), http.StatusOK, nil)
	c.expect(c.call(http.MethodGet, "/kura/v1/assets?cursor=not-a-cursor", nil), http.StatusBadRequest, nil)
	c.expect(c.call(http.MethodGet, "/kura/v1/assets/"+asset, nil), http.StatusOK, nil)
	c.expect(c.call(http.MethodGet, "/kura/v1/assets/ZZZZZZZZZZZZZZZ", nil), http.StatusNotFound, nil)

	c.expect(c.call(http.MethodPost, "/kura/v1/accounts", map[string]any{
		"ledger_id": ledger.ID, "alias": "@source", "name": "Source", "allow_overdraft": true,
	}), http.StatusCreated, &source)
	c.expect(c.call(http.MethodPost, "/kura/v1/accounts", map[string]any{
		"ledger_id": ledger.ID, "alias": "@destination", "name": "Destination", "holder_id": holder.ID,
	}), http.StatusCreated, &destination)
	c.expect(c.call(http.MethodPost, "/kura/v1/accounts", map[string]any{"ledger_id": ledger.ID, "unknown": true}), http.StatusBadRequest, nil)
	c.awaitProjected("/kura/v1/accounts/" + source.ID.String())
	c.awaitProjected("/kura/v1/accounts/" + destination.ID.String())
	c.expect(c.call(http.MethodGet, "/kura/v1/accounts?ledger_id="+ledger.ID.String(), nil), http.StatusOK, nil)
	c.expect(c.call(http.MethodGet, "/kura/v1/accounts?ledger_id=not-a-uuid", nil), http.StatusBadRequest, nil)
	c.expect(c.call(http.MethodGet, "/kura/v1/accounts/"+source.ID.String(), nil), http.StatusOK, nil)
	c.expect(c.call(http.MethodGet, "/kura/v1/accounts/"+unknown, nil), http.StatusNotFound, nil)
	c.expect(c.call(http.MethodPatch, "/kura/v1/accounts/"+source.ID.String(), map[string]any{"name": "Source account"}), http.StatusOK, nil)
	c.expect(c.call(http.MethodPatch, "/kura/v1/accounts/"+source.ID.String(), map[string]any{"status": "frozen"}), http.StatusBadRequest, nil)
	c.expect(c.call(http.MethodGet, "/kura/v1/holders/"+holder.ID.String()+"/accounts", nil), http.StatusOK, nil)
	c.expect(c.call(http.MethodGet, "/kura/v1/holders/not-a-uuid/accounts", nil), http.StatusBadRequest, nil)
	c.expect(c.call(http.MethodPut, "/kura/v1/accounts/"+source.ID.String()+"/balances/BRL", map[string]any{"overdraft_limit": "50000"}), http.StatusOK, nil)
	c.expect(c.call(http.MethodPut, "/kura/v1/accounts/"+destination.ID.String()+"/balances/BRL", map[string]any{"overdraft_limit": "1"}), http.StatusBadRequest, nil)
	return source, destination
}

func (c *conformance) checkRoutesAndFees(ledger apitypes.Ledger, source, destination apitypes.Account) {
	c.t.Helper()
	routes := "/kura/v1/ledgers/" + ledger.ID.String() + "/routes"
	legs := []apitypes.RouteLeg{paramLeg("payer", "debit", callAmount), fixedLeg("settlement", destination.ID, callAmount)}
	c.expect(c.call(http.MethodPost, routes, apitypes.CreateRouteRequest{Code: "conformance.out", Legs: legs}), http.StatusCreated, nil)
	c.expect(c.call(http.MethodPost, routes, map[string]any{}), http.StatusBadRequest, nil)
	c.awaitProjected(routes + "/conformance.out")
	c.expect(c.call(http.MethodGet, routes, nil), http.StatusOK, nil)
	c.expect(c.call(http.MethodGet, routes+"?limit=500", nil), http.StatusBadRequest, nil)
	c.expect(c.call(http.MethodGet, routes+"/conformance.out", nil), http.StatusOK, nil)
	c.expect(c.call(http.MethodGet, routes+"/missing.route", nil), http.StatusNotFound, nil)
	c.expect(c.call(http.MethodPut, routes+"/conformance.out", apitypes.UpdateRouteRequest{Legs: legs}), http.StatusOK, nil)
	c.expect(c.call(http.MethodPut, routes+"/conformance.out", map[string]any{}), http.StatusBadRequest, nil)
	c.expect(c.call(http.MethodGet, routes+"/conformance.out/versions/1", nil), http.StatusOK, nil)
	c.expect(c.call(http.MethodGet, routes+"/conformance.out/versions/first", nil), http.StatusBadRequest, nil)

	fees := routes + "/conformance.out/fees"
	fee := buildFee("conformance", destination.ID, buildTier("0", "50", 0))
	c.expect(c.call(http.MethodPut, fees, apitypes.PutFeePackageRequest{Fees: []apitypes.Fee{fee}}), http.StatusCreated, nil)
	c.expect(c.call(http.MethodPut, fees, map[string]any{}), http.StatusBadRequest, nil)
	c.awaitProjected(fees)
	c.expect(c.call(http.MethodGet, fees, nil), http.StatusOK, nil)
	c.expect(c.call(http.MethodGet, routes+"/missing.route/fees", nil), http.StatusNotFound, nil)
	c.expect(c.call(http.MethodGet, fees+"/versions/1", nil), http.StatusOK, nil)
	c.expect(c.call(http.MethodGet, fees+"/versions/first", nil), http.StatusBadRequest, nil)
	accounts := apitypes.AccountsByParam{"payer": source.ID}
	c.expect(c.call(http.MethodPost, fees+"/simulation", apitypes.SimulateFeesRequest{Amount: "1000", Accounts: &accounts}), http.StatusOK, nil)
	c.expect(c.call(http.MethodPost, fees+"/simulation", map[string]any{}), http.StatusBadRequest, nil)
	c.expect(c.call(http.MethodDelete, fees, nil), http.StatusOK, nil)
	c.expect(c.call(http.MethodDelete, routes+"/missing.route/fees", nil), http.StatusNotFound, nil)
	c.expect(c.call(http.MethodDelete, routes+"/conformance.out", nil), http.StatusOK, nil)
	c.expect(c.call(http.MethodDelete, routes+"/missing.route", nil), http.StatusNotFound, nil)
}

func (c *conformance) checkPostingsAndHolds(ledger apitypes.Ledger, source, destination apitypes.Account, unknown string) (apitypes.Transaction, apitypes.Hold) {
	c.t.Helper()
	transfer := map[string]any{"ledger_id": ledger.ID, "legs": []map[string]any{
		{"account_id": source.ID, "direction": "debit", "amount": "1000", "asset": "BRL"},
		{"account_id": destination.ID, "direction": "credit", "amount": "1000", "asset": "BRL"},
	}}
	var transaction apitypes.Transaction
	c.expect(c.call(http.MethodPost, "/kura/v1/transactions", transfer, withKey()...), http.StatusCreated, &transaction)
	c.expect(c.call(http.MethodPost, "/kura/v1/transactions", transfer), http.StatusBadRequest, nil)
	c.expect(c.call(http.MethodPost, "/kura/v1/transactions/"+transaction.ID.String()+"/reversal", map[string]any{}, withKey()...), http.StatusCreated, nil)
	c.expect(c.call(http.MethodPost, "/kura/v1/transactions/not-a-uuid/reversal", map[string]any{}, withKey()...), http.StatusBadRequest, nil)

	hold := map[string]any{"ledger_id": ledger.ID, "account_id": source.ID, "amount": "300", "asset": "BRL"}
	var committed, canceled apitypes.Hold
	c.expect(c.call(http.MethodPost, "/kura/v1/holds", hold, withKey()...), http.StatusCreated, &committed)
	c.expect(c.call(http.MethodPost, "/kura/v1/holds", hold), http.StatusBadRequest, nil)
	c.expect(c.call(http.MethodPost, "/kura/v1/holds", hold, withKey()...), http.StatusCreated, &canceled)
	capture := `{"legs":[` + buildLegJSON(ids.UUID(source.ID), "debit", "300") + `,` + buildLegJSON(ids.UUID(destination.ID), "credit", "300") + `]}`
	c.expect(c.call(http.MethodPost, "/kura/v1/holds/"+committed.ID.String()+"/commit", capture, withKey()...), http.StatusOK, nil)
	c.expect(c.call(http.MethodPost, "/kura/v1/holds/"+unknown+"/commit", capture, withKey()...), http.StatusNotFound, nil)
	c.expect(c.call(http.MethodPost, "/kura/v1/holds/"+canceled.ID.String()+"/cancel", nil, withKey()...), http.StatusOK, &canceled)
	c.expect(c.call(http.MethodPost, "/kura/v1/holds/"+unknown+"/cancel", nil, withKey()...), http.StatusNotFound, nil)
	return transaction, canceled
}

func (c *conformance) checkQueries(transaction apitypes.Transaction, destination apitypes.Account, unknown string) {
	c.t.Helper()
	path := "/kura/v1/transactions/" + transaction.ID.String()
	testkit.WaitFor(c.t, "the projection of the transaction", func() bool {
		return c.client.send(http.MethodGet, path, nil).status == http.StatusOK
	})
	c.expect(c.call(http.MethodGet, path+"?min_version=1", nil), http.StatusOK, nil)
	c.expect(c.call(http.MethodGet, "/kura/v1/transactions?ledger_id="+transaction.LedgerID.String()+"&limit=1", nil), http.StatusOK, nil)
	c.expect(c.call(http.MethodGet, "/kura/v1/transactions?ledger_id=not-a-uuid", nil), http.StatusBadRequest, nil)
	behind := c.call(http.MethodGet, "/kura/v1/transactions/"+unknown+"?min_version=999", nil)
	c.expect(behind, http.StatusConflict, nil)
	if behind.headers.Get("Retry-After") == "" {
		c.t.Errorf("409 without Retry-After")
	}

	balances := "/kura/v1/accounts/" + destination.ID.String() + "/balances"
	c.expect(c.call(http.MethodGet, balances, nil), http.StatusOK, nil)
	c.expect(c.call(http.MethodGet, balances+"?limit=x", nil), http.StatusBadRequest, nil)
	c.expect(c.call(http.MethodGet, balances+"/BRL", nil), http.StatusOK, nil)
	c.expect(c.call(http.MethodGet, balances+"/BRL?at=yesterday", nil), http.StatusBadRequest, nil)

	statement := "/kura/v1/accounts/" + destination.ID.String() + "/statement"
	c.expect(c.call(http.MethodGet, statement+"?asset=BRL", nil), http.StatusOK, nil)
	c.expect(c.call(http.MethodGet, statement, nil), http.StatusBadRequest, nil)
}

func (c *conformance) checkHoldQueries(hold apitypes.Hold, account apitypes.Account, unknown string) {
	c.t.Helper()
	path := "/kura/v1/holds/" + hold.ID.String()
	testkit.WaitFor(c.t, "the projection of the canceled hold", func() bool {
		return c.client.send(http.MethodGet, path+"?min_version="+strconv.FormatInt(hold.Version, 10), nil).status == http.StatusOK
	})
	c.expect(c.call(http.MethodGet, path, nil), http.StatusOK, nil)
	c.expect(c.call(http.MethodGet, "/kura/v1/holds/"+unknown, nil), http.StatusNotFound, nil)
	c.expect(c.call(http.MethodGet, "/kura/v1/holds?account_id="+account.ID.String()+"&status=canceled", nil), http.StatusOK, nil)
	c.expect(c.call(http.MethodGet, "/kura/v1/holds?status=expired", nil), http.StatusBadRequest, nil)
}

func (c *conformance) checkScheduledTransactions(ledger apitypes.Ledger, source, destination apitypes.Account, unknown string) {
	c.t.Helper()
	legs := []apitypes.Leg{
		{AccountID: source.ID, Direction: "debit", Amount: "100", Asset: "BRL"},
		{AccountID: destination.ID, Direction: "credit", Amount: "100", Asset: "BRL"},
	}
	request := apitypes.CreateScheduledTransactionRequest{LedgerID: ledger.ID, ExecuteAt: time.Now().Add(time.Hour), Legs: &legs}
	var scheduled apitypes.ScheduledTransaction
	c.expect(c.call(http.MethodPost, "/kura/v1/scheduled-transactions", request, withKey()...), http.StatusCreated, &scheduled)
	c.expect(c.call(http.MethodPost, "/kura/v1/scheduled-transactions", request), http.StatusBadRequest, nil)
	c.expect(c.call(http.MethodPost, "/kura/v1/scheduled-transactions/"+scheduled.ID.String()+"/cancel", nil), http.StatusOK, &scheduled)
	c.expect(c.call(http.MethodPost, "/kura/v1/scheduled-transactions/"+unknown+"/cancel", nil), http.StatusNotFound, nil)

	path := "/kura/v1/scheduled-transactions/" + scheduled.ID.String()
	c.awaitProjected(path + "?min_version=" + strconv.FormatInt(scheduled.Version, 10))
	c.expect(c.call(http.MethodGet, path, nil), http.StatusOK, nil)
	c.expect(c.call(http.MethodGet, "/kura/v1/scheduled-transactions/"+unknown, nil), http.StatusNotFound, nil)
	c.expect(c.call(http.MethodGet, "/kura/v1/scheduled-transactions?ledger_id="+ledger.ID.String()+"&status=canceled", nil), http.StatusOK, nil)
	c.expect(c.call(http.MethodGet, "/kura/v1/scheduled-transactions?status=pending", nil), http.StatusBadRequest, nil)
}

// checkDailyCloses moves the creation of a new ledger one day back, so that the closing worker closes that day.
func (c *conformance) checkDailyCloses() {
	c.t.Helper()
	var ledger apitypes.Ledger
	c.expect(c.call(http.MethodPost, "/kura/v1/ledgers", map[string]any{"name": "closes-" + ids.NewV7().String(), "timezone": "America/Sao_Paulo"}), http.StatusCreated, &ledger)
	tag, err := connect(c.t, shared.adminURL).Exec(context.Background(), `UPDATE kura_catalog.ledgers SET created_at = created_at - interval '1 day' WHERE id = $1`, ledger.ID)
	if err != nil || tag.RowsAffected() != 1 {
		c.t.Fatalf("backdate the ledger: %v", err)
	}
	loc, err := time.LoadLocation("America/Sao_Paulo")
	if err != nil {
		c.t.Fatal(err)
	}
	closes := "/kura/v1/ledgers/" + ledger.ID.String() + "/closes"
	day := closes + "/" + ledger.CreatedAt.In(loc).AddDate(0, 0, -1).Format("2006-01-02")
	c.awaitProjected(day)
	c.expect(c.call(http.MethodGet, closes+"?from=2020-01-01", nil), http.StatusOK, nil)
	c.expect(c.call(http.MethodGet, closes+"?from=yesterday", nil), http.StatusBadRequest, nil)
	c.expect(c.call(http.MethodGet, day, nil), http.StatusOK, nil)
	c.expect(c.call(http.MethodGet, closes+"/2020-01-01", nil), http.StatusNotFound, nil)
	c.expect(c.call(http.MethodGet, day+"/balances", nil), http.StatusOK, nil)
	c.expect(c.call(http.MethodGet, day+"/balances?asset=brl", nil), http.StatusBadRequest, nil)
}

func (c *conformance) checkLicense() {
	c.t.Helper()
	var installed apitypes.License
	c.expect(c.call(http.MethodGet, "/kura/v1/license", nil), http.StatusOK, &installed)
	if installed.State != "active" || !installed.RegistryMatches {
		c.t.Errorf("license = %+v", installed)
	}
	c.expect(c.call(http.MethodGet, "/kura/v1/license?state=", nil), http.StatusBadRequest, nil)
}

func (c *conformance) assertEveryOperationCovered() {
	c.t.Helper()
	for path, item := range c.doc.Paths.Map() {
		for method, op := range item.Operations() {
			if !c.covered[op.OperationID][true] || !c.covered[op.OperationID][false] {
				c.t.Errorf("%s (%s %s) needs a success and an error in this test, got %v", op.OperationID, method, path, c.covered[op.OperationID])
			}
		}
	}
}

func buildCPF() string {
	digits := make([]int, 9, 11)
	for i := range digits {
		digits[i] = rand.IntN(10)
	}
	for len(digits) < 11 {
		sum := 0
		for i, d := range digits {
			sum += d * (len(digits) + 1 - i)
		}
		check := sum * 10 % 11 % 10
		digits = append(digits, check)
	}
	var b strings.Builder
	for _, d := range digits {
		fmt.Fprintf(&b, "%d", d)
	}
	return b.String()
}
