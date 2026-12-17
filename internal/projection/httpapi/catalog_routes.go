package httpapi

import (
	"context"

	"github.com/kumi-blocks/libs/kumi-core/go/page"

	"github.com/kumi-blocks/kura/internal/apitypes"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
	"github.com/kumi-blocks/kura/internal/projection/domain"
	"github.com/kumi-blocks/kura/internal/projection/query"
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

func (q *QueryRoutes) getLedger(ctx context.Context, in *getLedgerInput) (*ledgerOutput, error) {
	snapshot, err := q.catalog.GetLedger.Execute(ctx, query.GetLedgerInput{ID: in.LedgerID, MinVersion: readOptionalVersion(in.MinVersion)})
	if err != nil {
		return nil, httpkit.ToRetryable(err)
	}
	return &ledgerOutput{Body: apitypes.Stored[apitypes.Ledger](snapshot.Body)}, nil
}

func (q *QueryRoutes) listLedgers(ctx context.Context, in *listLedgersInput) (*ledgerListOutput, error) {
	req, err := in.ParsePage(nil)
	if err != nil {
		return nil, err
	}
	result, err := q.catalog.ListLedgers.Execute(ctx, req)
	if err != nil {
		return nil, httpkit.ToRetryable(err)
	}
	return &ledgerListOutput{Body: toStoredList[apitypes.LedgerList](result, readSnapshotBody)}, nil
}

func (q *QueryRoutes) getAsset(ctx context.Context, in *getAssetInput) (*assetOutput, error) {
	snapshot, err := q.catalog.GetAsset.Execute(ctx, query.GetAssetInput{Code: in.Asset, MinVersion: readOptionalVersion(in.MinVersion)})
	if err != nil {
		return nil, httpkit.ToRetryable(err)
	}
	return &assetOutput{Body: apitypes.Stored[apitypes.Asset](snapshot.Body)}, nil
}

func (q *QueryRoutes) listAssets(ctx context.Context, in *listAssetsInput) (*assetListOutput, error) {
	req, err := in.ParsePage(nil)
	if err != nil {
		return nil, err
	}
	result, err := q.catalog.ListAssets.Execute(ctx, req)
	if err != nil {
		return nil, httpkit.ToRetryable(err)
	}
	return &assetListOutput{Body: toStoredList[apitypes.AssetList](result, readSnapshotBody)}, nil
}

func (q *QueryRoutes) getAccount(ctx context.Context, in *getAccountInput) (*accountOutput, error) {
	snapshot, err := q.catalog.GetAccount.Execute(ctx, query.GetAccountInput{ID: in.AccountID, MinVersion: readOptionalVersion(in.MinVersion)})
	if err != nil {
		return nil, httpkit.ToRetryable(err)
	}
	return &accountOutput{Body: apitypes.Stored[apitypes.Account](snapshot.Body)}, nil
}

func (q *QueryRoutes) listAccounts(ctx context.Context, in *listAccountsInput) (*accountListOutput, error) {
	req, err := in.ParsePage(page.Filters{
		"ledger_id": formatOptionalID(in.LedgerID), "external_id": in.ExternalID, "alias": in.Alias,
		"holder_id": formatOptionalID(in.HolderID),
	})
	if err != nil {
		return nil, err
	}
	filter := domain.AccountFilter{
		LedgerID:   readOptionalID(in.LedgerID),
		ExternalID: readOptionalString(in.ExternalID),
		Alias:      readOptionalString(in.Alias),
		HolderID:   readOptionalID(in.HolderID),
	}
	result, err := q.catalog.ListAccounts.Execute(ctx, query.ListAccountsInput{Filter: filter, Request: req})
	if err != nil {
		return nil, httpkit.ToRetryable(err)
	}
	return &accountListOutput{Body: toStoredList[apitypes.AccountList](result, readSnapshotBody)}, nil
}

func (q *QueryRoutes) listHolderAccounts(ctx context.Context, in *listHolderAccountsInput) (*accountListOutput, error) {
	req, err := in.ParsePage(page.Filters{"holder_id": in.HolderID.String()})
	if err != nil {
		return nil, err
	}
	result, err := q.catalog.ListHolderAccounts.Execute(ctx, query.ListHolderAccountsInput{HolderID: in.HolderID, Request: req})
	if err != nil {
		return nil, httpkit.ToRetryable(err)
	}
	return &accountListOutput{Body: toStoredList[apitypes.AccountList](result, readSnapshotBody)}, nil
}

func (q *QueryRoutes) getRoute(ctx context.Context, in *getRouteInput) (*routeOutput, error) {
	snapshot, err := q.catalog.GetRoute.Execute(ctx, query.GetRouteInput{
		Ref: domain.RouteRef{LedgerID: in.LedgerID, Code: in.RouteCode}, MinVersion: readOptionalVersion(in.MinVersion),
	})
	if err != nil {
		return nil, httpkit.ToRetryable(err)
	}
	return &routeOutput{Body: apitypes.Stored[apitypes.Route](snapshot.Body)}, nil
}

func (q *QueryRoutes) getRouteVersion(ctx context.Context, in *getRouteVersionInput) (*routeOutput, error) {
	snapshot, err := q.catalog.GetRoute.Execute(ctx, query.GetRouteInput{
		Ref: domain.RouteRef{LedgerID: in.LedgerID, Code: in.RouteCode, Version: in.RouteVersion},
	})
	if err != nil {
		return nil, httpkit.ToRetryable(err)
	}
	return &routeOutput{Body: apitypes.Stored[apitypes.Route](snapshot.Body)}, nil
}

func (q *QueryRoutes) listRoutes(ctx context.Context, in *listRoutesInput) (*routeListOutput, error) {
	req, err := in.ParsePage(page.Filters{"ledger_id": in.LedgerID.String()})
	if err != nil {
		return nil, err
	}
	result, err := q.catalog.ListRoutes.Execute(ctx, query.ListRoutesInput{LedgerID: in.LedgerID, Request: req})
	if err != nil {
		return nil, httpkit.ToRetryable(err)
	}
	return &routeListOutput{Body: toStoredList[apitypes.RouteList](result, readSnapshotBody)}, nil
}

func (q *QueryRoutes) getFeePackage(ctx context.Context, in *getFeePackageInput) (*feePackageOutput, error) {
	snapshot, err := q.catalog.GetFeePackage.Execute(ctx, query.GetFeePackageInput{
		Ref: domain.RouteRef{LedgerID: in.LedgerID, Code: in.RouteCode}, MinVersion: readOptionalVersion(in.MinVersion),
	})
	if err != nil {
		return nil, httpkit.ToRetryable(err)
	}
	return &feePackageOutput{Body: apitypes.Stored[apitypes.FeePackage](snapshot.Body)}, nil
}

func (q *QueryRoutes) getFeePackageVersion(ctx context.Context, in *getFeePackageVersionInput) (*feePackageOutput, error) {
	snapshot, err := q.catalog.GetFeePackage.Execute(ctx, query.GetFeePackageInput{
		Ref: domain.RouteRef{LedgerID: in.LedgerID, Code: in.RouteCode, Version: in.FeeVersion},
	})
	if err != nil {
		return nil, httpkit.ToRetryable(err)
	}
	return &feePackageOutput{Body: apitypes.Stored[apitypes.FeePackage](snapshot.Body)}, nil
}

func (q *QueryRoutes) getHolder(ctx context.Context, in *getHolderInput) (*holderOutput, error) {
	snapshot, err := q.catalog.GetHolder.Execute(ctx, query.GetHolderInput{ID: in.HolderID, MinVersion: readOptionalVersion(in.MinVersion)})
	if err != nil {
		return nil, httpkit.ToRetryable(err)
	}
	return &holderOutput{Body: apitypes.Stored[apitypes.Holder](snapshot.Body)}, nil
}

func (q *QueryRoutes) listHolders(ctx context.Context, in *listHoldersInput) (*holderListOutput, error) {
	req, err := in.ParsePage(page.Filters{"type": string(in.Type), "status": string(in.Status)})
	if err != nil {
		return nil, err
	}
	filter := domain.HolderFilter{Type: readOptionalString(string(in.Type)), Status: readOptionalString(string(in.Status))}
	result, err := q.catalog.ListHolders.Execute(ctx, query.ListHoldersInput{Filter: filter, Request: req})
	if err != nil {
		return nil, httpkit.ToRetryable(err)
	}
	return &holderListOutput{Body: toStoredList[apitypes.HolderList](result, readSnapshotBody)}, nil
}
