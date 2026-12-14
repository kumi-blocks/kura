package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-labs/kumi-core/go/ids"
	"github.com/kumi-labs/kumi-core/go/page"

	"github.com/kumi-labs/core-kura/internal/platform/contractkit"
	"github.com/kumi-labs/core-kura/internal/platform/httpkit"
	"github.com/kumi-labs/core-kura/internal/projection/domain"
	"github.com/kumi-labs/core-kura/internal/projection/query"
)

type CatalogUseCases struct {
	GetLedger          *query.GetLedger
	ListLedgers        *query.ListLedgers
	GetAsset           *query.GetAsset
	ListAssets         *query.ListAssets
	GetAccount         *query.GetAccount
	ListAccounts       *query.ListAccounts
	ListHolderAccounts *query.ListHolderAccounts
	GetRoute           *query.GetRoute
	ListRoutes         *query.ListRoutes
	GetFeePackage      *query.GetFeePackage
	GetHolder          *query.GetHolder
	ListHolders        *query.ListHolders
}

func (q *QueryRoutes) GetLedger(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.GetLedgerParams) {
	q.serve(w, r, "get_ledger", q.getLedger)
}

func (q *QueryRoutes) ListLedgers(w http.ResponseWriter, r *http.Request, _ ledgerrest.ListLedgersParams) {
	q.serve(w, r, "list_ledgers", q.listLedgers)
}

func (q *QueryRoutes) GetAsset(w http.ResponseWriter, r *http.Request, _ ledgerrest.AssetCodePath, _ ledgerrest.GetAssetParams) {
	q.serve(w, r, "get_asset", q.getAsset)
}

func (q *QueryRoutes) ListAssets(w http.ResponseWriter, r *http.Request, _ ledgerrest.ListAssetsParams) {
	q.serve(w, r, "list_assets", q.listAssets)
}

func (q *QueryRoutes) GetAccount(w http.ResponseWriter, r *http.Request, _ ledgerrest.AccountId, _ ledgerrest.GetAccountParams) {
	q.serve(w, r, "get_account", q.getAccount)
}

func (q *QueryRoutes) ListAccounts(w http.ResponseWriter, r *http.Request, _ ledgerrest.ListAccountsParams) {
	q.serve(w, r, "list_accounts", q.listAccounts)
}

func (q *QueryRoutes) ListHolderAccounts(w http.ResponseWriter, r *http.Request, _ ledgerrest.HolderId, _ ledgerrest.ListHolderAccountsParams) {
	q.serve(w, r, "list_holder_accounts", q.listHolderAccounts)
}

func (q *QueryRoutes) GetRoute(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.RouteCodePath, _ ledgerrest.GetRouteParams) {
	q.serve(w, r, "get_route", q.getRoute)
}

func (q *QueryRoutes) GetRouteVersion(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.RouteCodePath, _ ledgerrest.RouteVersionPath) {
	q.serve(w, r, "get_route_version", q.getRouteVersion)
}

func (q *QueryRoutes) ListRoutes(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.ListRoutesParams) {
	q.serve(w, r, "list_routes", q.listRoutes)
}

func (q *QueryRoutes) GetFeePackage(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.RouteCodePath, _ ledgerrest.GetFeePackageParams) {
	q.serve(w, r, "get_fee_package", q.getFeePackage)
}

func (q *QueryRoutes) GetFeePackageVersion(w http.ResponseWriter, r *http.Request, _ ledgerrest.LedgerId, _ ledgerrest.RouteCodePath, _ ledgerrest.FeeVersionPath) {
	q.serve(w, r, "get_fee_package_version", q.getFeePackageVersion)
}

func (q *QueryRoutes) GetHolder(w http.ResponseWriter, r *http.Request, _ ledgerrest.HolderId, _ ledgerrest.GetHolderParams) {
	q.serve(w, r, "get_holder", q.getHolder)
}

func (q *QueryRoutes) ListHolders(w http.ResponseWriter, r *http.Request, _ ledgerrest.ListHoldersParams) {
	q.serve(w, r, "list_holders", q.listHolders)
}

func (q *QueryRoutes) getLedger(w http.ResponseWriter, r *http.Request) error {
	id, minVersion, err := readPathIDAndMinVersion(r, "ledger_id")
	if err != nil {
		return err
	}
	return q.respondSnapshot(w, r)(q.catalog.GetLedger.Execute(r.Context(), query.GetLedgerInput{ID: id, MinVersion: minVersion}))
}

func (q *QueryRoutes) listLedgers(w http.ResponseWriter, r *http.Request) error {
	req, err := page.ParseQuery(r.URL.Query(), nil)
	if err != nil {
		return err
	}
	return q.respondPage(w, r)(q.catalog.ListLedgers.Execute(r.Context(), req))
}

func (q *QueryRoutes) getAsset(w http.ResponseWriter, r *http.Request) error {
	var problems httpkit.FieldErrors
	code := r.PathValue("asset")
	problems.CheckPattern("asset", code, httpkit.AssetCodePattern)
	if err := problems.ToError(); err != nil {
		return err
	}
	minVersion, err := httpkit.ReadMinVersion(r)
	if err != nil {
		return err
	}
	return q.respondSnapshot(w, r)(q.catalog.GetAsset.Execute(r.Context(), query.GetAssetInput{Code: code, MinVersion: minVersion}))
}

func (q *QueryRoutes) listAssets(w http.ResponseWriter, r *http.Request) error {
	req, err := page.ParseQuery(r.URL.Query(), nil)
	if err != nil {
		return err
	}
	return q.respondPage(w, r)(q.catalog.ListAssets.Execute(r.Context(), req))
}

func (q *QueryRoutes) getAccount(w http.ResponseWriter, r *http.Request) error {
	id, minVersion, err := readPathIDAndMinVersion(r, "account_id")
	if err != nil {
		return err
	}
	return q.respondSnapshot(w, r)(q.catalog.GetAccount.Execute(r.Context(), query.GetAccountInput{ID: id, MinVersion: minVersion}))
}

func (q *QueryRoutes) listAccounts(w http.ResponseWriter, r *http.Request) error {
	values := r.URL.Query()
	var (
		filter   domain.AccountFilter
		problems httpkit.FieldErrors
	)
	filter.LedgerID = readOptionalID(values, "ledger_id", &problems)
	filter.ExternalID = readOptionalExternalID(values, &problems)
	filter.HolderID = readOptionalID(values, "holder_id", &problems)
	if values.Has("alias") {
		alias := values.Get("alias")
		problems.CheckLength("alias", alias, 1, maxExternalIDLength)
		filter.Alias = &alias
	}
	if err := problems.ToError(); err != nil {
		return err
	}
	req, err := page.ParseQuery(values, page.Filters{
		"ledger_id": values.Get("ledger_id"), "external_id": values.Get("external_id"), "alias": values.Get("alias"),
		"holder_id": values.Get("holder_id"),
	})
	if err != nil {
		return err
	}
	return q.respondPage(w, r)(q.catalog.ListAccounts.Execute(r.Context(), query.ListAccountsInput{Filter: filter, Request: req}))
}

func (q *QueryRoutes) listHolderAccounts(w http.ResponseWriter, r *http.Request) error {
	holderID, err := httpkit.ReadPathID(r, "holder_id")
	if err != nil {
		return err
	}
	req, err := page.ParseQuery(r.URL.Query(), page.Filters{"holder_id": holderID.String()})
	if err != nil {
		return err
	}
	return q.respondPage(w, r)(q.catalog.ListHolderAccounts.Execute(r.Context(), query.ListHolderAccountsInput{HolderID: holderID, Request: req}))
}

func (q *QueryRoutes) getRoute(w http.ResponseWriter, r *http.Request) error {
	ref, err := readRouteRef(r, "")
	if err != nil {
		return err
	}
	minVersion, err := httpkit.ReadMinVersion(r)
	if err != nil {
		return err
	}
	return q.respondSnapshot(w, r)(q.catalog.GetRoute.Execute(r.Context(), query.GetRouteInput{Ref: ref, MinVersion: minVersion}))
}

func (q *QueryRoutes) getRouteVersion(w http.ResponseWriter, r *http.Request) error {
	ref, err := readRouteRef(r, "route_version")
	if err != nil {
		return err
	}
	return q.respondSnapshot(w, r)(q.catalog.GetRoute.Execute(r.Context(), query.GetRouteInput{Ref: ref}))
}

func (q *QueryRoutes) listRoutes(w http.ResponseWriter, r *http.Request) error {
	ledgerID, err := httpkit.ReadPathID(r, "ledger_id")
	if err != nil {
		return err
	}
	req, err := page.ParseQuery(r.URL.Query(), page.Filters{"ledger_id": ledgerID.String()})
	if err != nil {
		return err
	}
	return q.respondPage(w, r)(q.catalog.ListRoutes.Execute(r.Context(), query.ListRoutesInput{LedgerID: ledgerID, Request: req}))
}

func (q *QueryRoutes) getFeePackage(w http.ResponseWriter, r *http.Request) error {
	ref, err := readRouteRef(r, "")
	if err != nil {
		return err
	}
	minVersion, err := httpkit.ReadMinVersion(r)
	if err != nil {
		return err
	}
	return q.respondSnapshot(w, r)(q.catalog.GetFeePackage.Execute(r.Context(), query.GetFeePackageInput{Ref: ref, MinVersion: minVersion}))
}

func (q *QueryRoutes) getFeePackageVersion(w http.ResponseWriter, r *http.Request) error {
	ref, err := readRouteRef(r, "fee_version")
	if err != nil {
		return err
	}
	return q.respondSnapshot(w, r)(q.catalog.GetFeePackage.Execute(r.Context(), query.GetFeePackageInput{Ref: ref}))
}

func (q *QueryRoutes) getHolder(w http.ResponseWriter, r *http.Request) error {
	id, minVersion, err := readPathIDAndMinVersion(r, "holder_id")
	if err != nil {
		return err
	}
	return q.respondSnapshot(w, r)(q.catalog.GetHolder.Execute(r.Context(), query.GetHolderInput{ID: id, MinVersion: minVersion}))
}

func (q *QueryRoutes) listHolders(w http.ResponseWriter, r *http.Request) error {
	values := r.URL.Query()
	var (
		filter   domain.HolderFilter
		problems httpkit.FieldErrors
	)
	if values.Has("type") {
		holderType := values.Get("type")
		if !ledgerrest.HolderType(holderType).Valid() {
			problems.Add("type", "must be individual or company")
		}
		filter.Type = &holderType
	}
	if values.Has("status") {
		status := values.Get("status")
		if !ledgerrest.HolderStatus(status).Valid() {
			problems.Add("status", "must be active or inactive")
		}
		filter.Status = &status
	}
	if err := problems.ToError(); err != nil {
		return err
	}
	req, err := page.ParseQuery(values, page.Filters{"type": values.Get("type"), "status": values.Get("status")})
	if err != nil {
		return err
	}
	return q.respondPage(w, r)(q.catalog.ListHolders.Execute(r.Context(), query.ListHoldersInput{Filter: filter, Request: req}))
}

func (q *QueryRoutes) respondSnapshot(w http.ResponseWriter, r *http.Request) func(domain.Snapshot, error) error {
	return func(snapshot domain.Snapshot, err error) error {
		if err != nil {
			return err
		}
		return q.respond(r.Context(), w, snapshot.Body)
	}
}

func (q *QueryRoutes) respondPage(w http.ResponseWriter, r *http.Request) func(page.Page[domain.Snapshot], error) error {
	return func(result page.Page[domain.Snapshot], err error) error {
		if err != nil {
			return err
		}
		data := make([]json.RawMessage, 0, len(result.Items))
		for _, item := range result.Items {
			data = append(data, item.Body)
		}
		return q.respond(r.Context(), w, rawList{Data: data, Page: contractkit.ToPage(result.Info())})
	}
}

func readPathIDAndMinVersion(r *http.Request, name string) (ids.UUID, *int64, error) {
	id, err := httpkit.ReadPathID(r, name)
	if err != nil {
		return ids.Nil, nil, err
	}
	minVersion, err := httpkit.ReadMinVersion(r)
	return id, minVersion, err
}

// readRouteRef reads the ledger and route code of the path, and the version named by versionParam when there is one.
func readRouteRef(r *http.Request, versionParam string) (domain.RouteRef, error) {
	ledgerID, err := httpkit.ReadPathID(r, "ledger_id")
	if err != nil {
		return domain.RouteRef{}, err
	}
	var problems httpkit.FieldErrors
	ref := domain.RouteRef{LedgerID: ledgerID, Code: r.PathValue("route_code")}
	problems.CheckPattern("route_code", ref.Code, httpkit.RouteCodePattern)
	if versionParam != "" {
		version, parseErr := strconv.ParseInt(r.PathValue(versionParam), 10, 64)
		if parseErr != nil || version < 1 {
			problems.Add(versionParam, "must be a positive integer")
		}
		ref.Version = version
	}
	return ref, problems.ToError()
}
