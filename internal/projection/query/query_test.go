package query

import (
	"context"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/page"

	"github.com/kumi-blocks/kura/internal/errcodes"
	"github.com/kumi-blocks/kura/internal/projection/domain"
)

type fakeReadModel struct {
	transaction *domain.Transaction
	hold        *domain.Hold
	holds       []domain.Hold
	current     *domain.Balance
	past        *domain.Balance
	statement   []domain.StatementEntry
}

func (f fakeReadModel) GetTransaction(context.Context, ids.UUID) (domain.Transaction, error) {
	if f.transaction == nil {
		return domain.Transaction{}, errs.New(errs.NotFound, "missing")
	}
	return *f.transaction, nil
}

func (f fakeReadModel) ListTransactions(context.Context, domain.TransactionFilter, page.Request) ([]domain.Transaction, error) {
	if f.transaction == nil {
		return nil, nil
	}
	return []domain.Transaction{*f.transaction, *f.transaction}, nil
}

func (f fakeReadModel) GetHold(context.Context, ids.UUID) (domain.Hold, error) {
	if f.hold == nil {
		return domain.Hold{}, errs.New(errs.NotFound, "missing")
	}
	return *f.hold, nil
}

func (f fakeReadModel) ListHolds(context.Context, domain.HoldFilter, page.Request) ([]domain.Hold, error) {
	return f.holds, nil
}

func (f fakeReadModel) GetBalance(_ context.Context, _ domain.BalanceRef, at *time.Time) (domain.Balance, error) {
	balance := f.current
	if at != nil {
		balance = f.past
	}
	if balance == nil {
		return domain.Balance{}, errs.New(errs.NotFound, "missing")
	}
	return *balance, nil
}

func (f fakeReadModel) ListBalances(context.Context, ids.UUID, *time.Time, page.Request) ([]domain.Balance, error) {
	return []domain.Balance{*f.current}, nil
}

func (f fakeReadModel) ListStatement(context.Context, domain.StatementFilter, page.Request) ([]domain.StatementEntry, error) {
	return f.statement, nil
}

func TestGetTransactionComparesMinVersion(t *testing.T) {
	ctx := context.Background()
	found := fakeReadModel{transaction: &domain.Transaction{Version: 1}}
	if _, err := NewGetTransaction(found).Execute(ctx, GetTransactionInput{MinVersion: new(int64(1))}); err != nil {
		t.Errorf("version reached: %v", err)
	}
	if _, err := NewGetTransaction(found).Execute(ctx, GetTransactionInput{MinVersion: new(int64(2))}); !errs.HasCode(err, errcodes.MinVersionNotReached) {
		t.Errorf("want conflict when behind, got %v", err)
	}
	missing := fakeReadModel{}
	if _, err := NewGetTransaction(missing).Execute(ctx, GetTransactionInput{}); !errs.HasCode(err, errs.NotFound) {
		t.Errorf("want not found without min_version, got %v", err)
	}
	if _, err := NewGetTransaction(missing).Execute(ctx, GetTransactionInput{MinVersion: new(int64(1))}); !errs.HasCode(err, errcodes.MinVersionNotReached) {
		t.Errorf("want conflict for a transaction not projected yet, got %v", err)
	}
}

func TestGetBalanceAtChecksMinVersionOnTheCurrentBalance(t *testing.T) {
	ctx := context.Background()
	readModel := fakeReadModel{current: &domain.Balance{Version: 5}, past: &domain.Balance{Version: 2, Posted: 10}}
	at := time.Now()
	got, err := NewGetBalance(readModel).Execute(ctx, GetBalanceInput{At: &at, MinVersion: new(int64(5))})
	if err != nil || got.Posted != 10 {
		t.Errorf("want the past balance once the projection reached 5, got %+v %v", got, err)
	}
	if _, err := NewGetBalance(readModel).Execute(ctx, GetBalanceInput{At: &at, MinVersion: new(int64(6))}); !errs.HasCode(err, errcodes.MinVersionNotReached) {
		t.Errorf("want conflict, got %v", err)
	}
}

func TestGetStatementPagesByVersion(t *testing.T) {
	ctx := context.Background()
	readModel := fakeReadModel{
		current:   &domain.Balance{Version: 3},
		statement: []domain.StatementEntry{{Version: 3, EntryID: ids.NewV7()}, {Version: 2, EntryID: ids.NewV7()}},
	}
	result, err := NewGetStatement(readModel).Execute(ctx, GetStatementInput{Request: page.Request{Limit: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if !result.HasMore || len(result.Items) != 1 {
		t.Fatalf("page = %+v", result)
	}
	cursor, err := page.DecodeCursor(result.NextCursor, "")
	if err != nil || cursor.Key != "3" {
		t.Errorf("cursor = %+v %v", cursor, err)
	}
	if _, err := NewGetStatement(readModel).Execute(ctx, GetStatementInput{MinVersion: new(int64(4)), Request: page.Request{Limit: 1}}); !errs.HasCode(err, errcodes.MinVersionNotReached) {
		t.Errorf("want conflict, got %v", err)
	}
	if _, err := NewGetStatement(fakeReadModel{}).Execute(ctx, GetStatementInput{Request: page.Request{Limit: 1}}); !errs.HasCode(err, errs.NotFound) {
		t.Errorf("want not found for an unknown balance, got %v", err)
	}
}

func TestListBalancesUsesAssetAndKeyAsCursor(t *testing.T) {
	readModel := fakeReadModel{current: &domain.Balance{BalanceRef: domain.BalanceRef{AccountID: ids.NewV7(), Asset: "BRL", BalanceKey: "default"}}}
	result, err := NewListBalances(readModel).Execute(context.Background(), ListBalancesInput{Request: page.Request{Limit: 1}})
	if err != nil || len(result.Items) != 1 || result.HasMore {
		t.Fatalf("page = %+v %v", result, err)
	}
	if got := cursorOfBalance(result.Items[0]); got.Key != "BRL default" {
		t.Errorf("cursor key = %q", got.Key)
	}
}

func TestGetHoldComparesMinVersion(t *testing.T) {
	ctx := context.Background()
	found := fakeReadModel{hold: &domain.Hold{Version: 2}}
	if _, err := NewGetHold(found).Execute(ctx, GetHoldInput{MinVersion: new(int64(2))}); err != nil {
		t.Errorf("version reached: %v", err)
	}
	if _, err := NewGetHold(found).Execute(ctx, GetHoldInput{MinVersion: new(int64(3))}); !errs.HasCode(err, errcodes.MinVersionNotReached) {
		t.Errorf("want conflict when behind, got %v", err)
	}
	if _, err := NewGetHold(fakeReadModel{}).Execute(ctx, GetHoldInput{}); !errs.HasCode(err, errs.NotFound) {
		t.Errorf("want not found without min_version, got %v", err)
	}
	if _, err := NewGetHold(fakeReadModel{}).Execute(ctx, GetHoldInput{MinVersion: new(int64(1))}); !errs.HasCode(err, errcodes.MinVersionNotReached) {
		t.Errorf("want conflict for a hold not projected yet, got %v", err)
	}
}

func TestListTransactionsAndHoldsPageById(t *testing.T) {
	ctx := context.Background()
	transaction := domain.Transaction{ID: ids.NewV7()}
	transactions, err := NewListTransactions(fakeReadModel{transaction: &transaction}).Execute(ctx, ListTransactionsInput{Request: page.Request{Limit: 1}})
	if err != nil || !transactions.HasMore || len(transactions.Items) != 1 {
		t.Fatalf("transactions = %+v %v", transactions, err)
	}
	if cursor, decodeErr := page.DecodeCursor(transactions.NextCursor, ""); decodeErr != nil || cursor.ID != transaction.ID {
		t.Errorf("cursor = %+v %v", cursor, decodeErr)
	}
	hold := domain.Hold{ID: ids.NewV7()}
	holds, err := NewListHolds(fakeReadModel{holds: []domain.Hold{hold}}).Execute(ctx, ListHoldsInput{Request: page.Request{Limit: 1}})
	if err != nil || holds.HasMore || len(holds.Items) != 1 || cursorOfHold(holds.Items[0]).ID != hold.ID {
		t.Fatalf("holds = %+v %v", holds, err)
	}
}

type fakeScheduledReadModel struct {
	snapshot *domain.Snapshot
}

func (f fakeScheduledReadModel) GetScheduledTransaction(context.Context, ids.UUID) (domain.Snapshot, error) {
	if f.snapshot == nil {
		return domain.Snapshot{}, errs.New(errs.NotFound, "missing")
	}
	return *f.snapshot, nil
}

func (f fakeScheduledReadModel) ListScheduledTransactions(context.Context, domain.ScheduledTransactionFilter, page.Request) ([]domain.Snapshot, error) {
	if f.snapshot == nil {
		return nil, nil
	}
	return []domain.Snapshot{*f.snapshot, *f.snapshot}, nil
}

func TestGetScheduledTransactionComparesMinVersion(t *testing.T) {
	ctx := context.Background()
	found := fakeScheduledReadModel{snapshot: &domain.Snapshot{ID: ids.NewV7(), Version: 2}}
	if _, err := NewGetScheduledTransaction(found).Execute(ctx, GetScheduledTransactionInput{MinVersion: new(int64(2))}); err != nil {
		t.Errorf("version reached: %v", err)
	}
	if _, err := NewGetScheduledTransaction(found).Execute(ctx, GetScheduledTransactionInput{MinVersion: new(int64(3))}); !errs.HasCode(err, errcodes.MinVersionNotReached) {
		t.Errorf("want conflict when behind, got %v", err)
	}
	if _, err := NewGetScheduledTransaction(fakeScheduledReadModel{}).Execute(ctx, GetScheduledTransactionInput{MinVersion: new(int64(1))}); !errs.HasCode(err, errcodes.MinVersionNotReached) {
		t.Errorf("want conflict when not projected with min_version, got %v", err)
	}
}

func TestListScheduledTransactionsPagesById(t *testing.T) {
	snapshot := domain.Snapshot{ID: ids.NewV7(), Version: 1}
	result, err := NewListScheduledTransactions(fakeScheduledReadModel{snapshot: &snapshot}).Execute(context.Background(),
		ListScheduledTransactionsInput{Request: page.Request{Limit: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || !result.Info().HasMore || result.Info().NextCursor == nil {
		t.Fatalf("page = %+v", result.Info())
	}
}
