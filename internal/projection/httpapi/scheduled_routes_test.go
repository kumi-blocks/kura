package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/page"

	"github.com/kumi-blocks/kura/internal/projection/domain"
)

func (s *stubCatalog) GetScheduledTransaction(context.Context, ids.UUID) (domain.Snapshot, error) {
	return s.readOne()
}

func (s *stubCatalog) ListScheduledTransactions(_ context.Context, filter domain.ScheduledTransactionFilter, _ page.Request) ([]domain.Snapshot, error) {
	s.scheduled = filter
	return []domain.Snapshot{stubSnapshot}, nil
}

func TestScheduledTransactionReadsWriteTheProjectedBodies(t *testing.T) {
	catalog := &stubCatalog{}
	router := newRouterWith(&stubReadModel{}, catalog)
	ledger := ids.NewV7()

	if rec := serve(router, "/ledger/v1/scheduled-transactions/"+ids.NewV7().String()); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"id":"s"}` {
		t.Errorf("get: status %d body %s", rec.Code, rec.Body)
	}
	rec := serve(router, "/ledger/v1/scheduled-transactions?ledger_id="+ledger.String()+"&status=failed&external_id=rent")
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), `{"data":[{"id":"s"}]`) {
		t.Errorf("list: status %d body %s", rec.Code, rec.Body)
	}
	if f := catalog.scheduled; *f.LedgerID != ledger || *f.Status != "failed" || *f.ExternalID != "rent" {
		t.Errorf("filter = %+v", f)
	}
}

func TestScheduledTransactionReadsAreValidated(t *testing.T) {
	router := newRouterWith(&stubReadModel{}, &stubCatalog{})
	for _, path := range []string{
		"/ledger/v1/scheduled-transactions/not-a-uuid", "/ledger/v1/scheduled-transactions?status=done", "/ledger/v1/scheduled-transactions?ledger_id=x",
		"/ledger/v1/scheduled-transactions?external_id=", "/ledger/v1/scheduled-transactions?limit=0",
		"/ledger/v1/scheduled-transactions/" + ids.NewV7().String() + "?min_version=0",
	} {
		if rec := serve(router, path); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400: %s", path, rec.Code, rec.Body)
		}
	}
}

func TestScheduledTransactionBehindTheWriteAnswersConflict(t *testing.T) {
	id := ids.NewV7().String()
	if rec := serve(newRouterWith(&stubReadModel{}, &stubCatalog{}), "/ledger/v1/scheduled-transactions/"+id+"?min_version=2"); rec.Code != http.StatusConflict {
		t.Errorf("behind min_version: status %d", rec.Code)
	}
	missing := newRouterWith(&stubReadModel{}, &stubCatalog{missing: true})
	if rec := serve(missing, "/ledger/v1/scheduled-transactions/"+id+"?min_version=1"); rec.Code != http.StatusConflict {
		t.Errorf("not projected yet with min_version: status %d", rec.Code)
	}
	if rec := serve(missing, "/ledger/v1/scheduled-transactions/"+id); rec.Code != http.StatusNotFound {
		t.Errorf("not projected without min_version: status %d", rec.Code)
	}
}
