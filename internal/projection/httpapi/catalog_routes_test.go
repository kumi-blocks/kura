package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/page"

	"github.com/kumi-blocks/kura/internal/projection/domain"
)

// stubCatalog answers every read with one snapshot at version 1 and records the last filter and route asked for.
type stubCatalog struct {
	accounts  domain.AccountFilter
	holders   domain.HolderFilter
	route     domain.RouteRef
	scheduled domain.ScheduledTransactionFilter
	missing   bool
}

var stubSnapshot = domain.Snapshot{ID: ids.NewV7(), Key: "pix.out", Version: 1, Body: []byte(`{"id":"s"}`)}

func (s *stubCatalog) readOne() (domain.Snapshot, error) {
	if s.missing {
		return domain.Snapshot{}, errs.New(errs.NotFound, "missing")
	}
	return stubSnapshot, nil
}

func (s *stubCatalog) GetLedger(context.Context, ids.UUID) (domain.Snapshot, error) {
	return s.readOne()
}

func (s *stubCatalog) ListLedgers(context.Context, page.Request) ([]domain.Snapshot, error) {
	return []domain.Snapshot{stubSnapshot}, nil
}

func (s *stubCatalog) GetAsset(context.Context, string) (domain.Snapshot, error) { return s.readOne() }

func (s *stubCatalog) ListAssets(context.Context, page.Request) ([]domain.Snapshot, error) {
	return []domain.Snapshot{stubSnapshot}, nil
}

func (s *stubCatalog) GetAccount(context.Context, ids.UUID) (domain.Snapshot, error) {
	return s.readOne()
}

func (s *stubCatalog) ListAccounts(_ context.Context, filter domain.AccountFilter, _ page.Request) ([]domain.Snapshot, error) {
	s.accounts = filter
	return []domain.Snapshot{stubSnapshot}, nil
}

func (s *stubCatalog) GetRoute(_ context.Context, ref domain.RouteRef) (domain.Snapshot, error) {
	s.route = ref
	return s.readOne()
}

func (s *stubCatalog) ListRoutes(context.Context, ids.UUID, page.Request) ([]domain.Snapshot, error) {
	return []domain.Snapshot{stubSnapshot, stubSnapshot}, nil
}

func (s *stubCatalog) GetFeePackage(_ context.Context, ref domain.RouteRef) (domain.Snapshot, error) {
	s.route = ref
	return s.readOne()
}

func (s *stubCatalog) GetHolder(context.Context, ids.UUID) (domain.Snapshot, error) {
	return s.readOne()
}

func (s *stubCatalog) ListHolders(_ context.Context, filter domain.HolderFilter, _ page.Request) ([]domain.Snapshot, error) {
	s.holders = filter
	return []domain.Snapshot{stubSnapshot}, nil
}

func TestCatalogReadsWriteTheProjectedBodies(t *testing.T) {
	router := newRouterWith(&stubReadModel{}, &stubCatalog{})
	id, ledger := ids.NewV7().String(), ids.NewV7().String()
	for _, path := range []string{
		"/ledger/v1/ledgers/" + id, "/ledger/v1/assets/BRL", "/ledger/v1/accounts/" + id, "/ledger/v1/holders/" + id,
		"/ledger/v1/ledgers/" + ledger + "/routes/pix.out", "/ledger/v1/ledgers/" + ledger + "/routes/pix.out/versions/1",
		"/ledger/v1/ledgers/" + ledger + "/routes/pix.out/fees", "/ledger/v1/ledgers/" + ledger + "/routes/pix.out/fees/versions/1",
	} {
		if rec := serve(router, path); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"id":"s"}` {
			t.Errorf("%s: status %d body %s", path, rec.Code, rec.Body)
		}
	}
	for _, path := range []string{"/ledger/v1/ledgers", "/ledger/v1/assets", "/ledger/v1/accounts", "/ledger/v1/holders", "/ledger/v1/holders/" + id + "/accounts"} {
		if rec := serve(router, path); rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), `{"data":[{"id":"s"}]`) {
			t.Errorf("%s: status %d body %s", path, rec.Code, rec.Body)
		}
	}
}

func TestListRoutesPagesByCode(t *testing.T) {
	rec := serve(newRouterWith(&stubReadModel{}, &stubCatalog{}), "/ledger/v1/ledgers/"+ids.NewV7().String()+"/routes?limit=1")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"has_more":true`) || !strings.Contains(rec.Body.String(), `"next_cursor":"`) {
		t.Fatalf("status %d body %s", rec.Code, rec.Body)
	}
}

func TestCatalogReadsPassFiltersAndVersions(t *testing.T) {
	catalog := &stubCatalog{}
	router := newRouterWith(&stubReadModel{}, catalog)
	ledger, holder := ids.NewV7(), ids.NewV7()

	serve(router, "/ledger/v1/accounts?ledger_id="+ledger.String()+"&holder_id="+holder.String()+"&alias=%40a&external_id=e-1")
	if f := catalog.accounts; *f.LedgerID != ledger || *f.HolderID != holder || *f.Alias != "@a" || *f.ExternalID != "e-1" {
		t.Errorf("account filter = %+v", f)
	}
	serve(router, "/ledger/v1/holders?type=company&status=inactive")
	if f := catalog.holders; *f.Type != "company" || *f.Status != "inactive" {
		t.Errorf("holder filter = %+v", f)
	}
	serve(router, "/ledger/v1/ledgers/"+ledger.String()+"/routes/pix.out/fees/versions/7")
	if catalog.route != (domain.RouteRef{LedgerID: ledger, Code: "pix.out", Version: 7}) {
		t.Errorf("route = %+v", catalog.route)
	}
}

func TestCatalogReadsAreValidated(t *testing.T) {
	router := newRouterWith(&stubReadModel{}, &stubCatalog{})
	ledger := ids.NewV7().String()
	for _, path := range []string{
		"/ledger/v1/ledgers/not-a-uuid", "/ledger/v1/ledgers?limit=0", "/ledger/v1/assets/brl", "/ledger/v1/assets?cursor=bad",
		"/ledger/v1/accounts/not-a-uuid", "/ledger/v1/accounts?ledger_id=x", "/ledger/v1/accounts?holder_id=x", "/ledger/v1/accounts?alias=",
		"/ledger/v1/holders/not-a-uuid/accounts", "/ledger/v1/holders?type=robot", "/ledger/v1/holders?status=gone",
		"/ledger/v1/ledgers/" + ledger + "/routes/Pix", "/ledger/v1/ledgers/" + ledger + "/routes/pix.out/versions/first",
		"/ledger/v1/ledgers/" + ledger + "/routes/pix.out/fees/versions/0", "/ledger/v1/ledgers/x/routes",
		"/ledger/v1/ledgers/" + ledger + "/routes/pix.out?min_version=0", "/ledger/v1/ledgers/" + ledger + "/routes/pix.out/fees?min_version=x",
		"/ledger/v1/ledgers/x/routes/pix.out/fees", "/ledger/v1/assets/BRL?min_version=0",
	} {
		if rec := serve(router, path); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400: %s", path, rec.Code, rec.Body)
		}
	}
}

func TestCatalogReadBehindTheWriteAnswersConflict(t *testing.T) {
	router := newRouterWith(&stubReadModel{}, &stubCatalog{missing: true})
	id := ids.NewV7().String()
	if rec := serve(router, "/ledger/v1/accounts/"+id+"?min_version=1"); rec.Code != http.StatusConflict || rec.Header().Get("Retry-After") == "" {
		t.Errorf("not projected yet with min_version: status %d", rec.Code)
	}
	if rec := serve(router, "/ledger/v1/accounts/"+id); rec.Code != http.StatusNotFound {
		t.Errorf("not projected without min_version: status %d", rec.Code)
	}
	if rec := serve(router, "/ledger/v1/holders/"+id+"/accounts"); rec.Code != http.StatusNotFound {
		t.Errorf("accounts of an unknown holder: status %d", rec.Code)
	}
	if rec := serve(newRouterWith(&stubReadModel{}, &stubCatalog{}), "/ledger/v1/ledgers/"+id+"?min_version=2"); rec.Code != http.StatusConflict {
		t.Errorf("behind min_version: status %d", rec.Code)
	}
}
