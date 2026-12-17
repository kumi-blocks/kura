package command

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/money"

	"github.com/kumi-blocks/kura/internal/catalog/catalogapi"
	"github.com/kumi-blocks/kura/internal/fees/feesapi"
)

type fakeStore struct {
	ledgerID        ids.UUID
	assets          map[money.Asset]bool
	accounts        map[ids.UUID]domain.PostingAccount
	balances        map[domain.BalanceRef]domain.Balance
	idem            map[string]domain.StoredResponse
	inProgress      bool
	saved           []domain.Transaction
	published       []domain.Transaction
	holds           map[ids.UUID]domain.Hold
	holdEvents      []domain.Hold
	reversed        []domain.Transaction
	failSave        error
	routes          []catalogapi.Route
	fees            map[string]feesapi.Assessment
	feeErr          error
	charges         []feesapi.Charge
	scheduled       map[ids.UUID]domain.ScheduledTransaction
	scheduledEvents []domain.ScheduledTransaction
	brokenScheduled ids.UUID
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		ledgerID:  ids.NewV7(),
		assets:    map[money.Asset]bool{"BRL": true},
		accounts:  map[ids.UUID]domain.PostingAccount{},
		balances:  map[domain.BalanceRef]domain.Balance{},
		idem:      map[string]domain.StoredResponse{},
		holds:     map[ids.UUID]domain.Hold{},
		scheduled: map[ids.UUID]domain.ScheduledTransaction{},
	}
}

func (f *fakeStore) addAccount(posted int64) ids.UUID {
	id := ids.NewV7()
	f.accounts[id] = domain.PostingAccount{ID: id, NormalSide: domain.DirectionCredit, Status: domain.PostingAccountActive}
	ref := domain.BalanceRef{AccountID: id, Asset: "BRL", Key: domain.DefaultBalanceKey}
	f.balances[ref] = domain.Balance{Ref: ref, Posted: posted, Version: 1}
	return id
}

func (f *fakeStore) RunInTx(ctx context.Context, fn func(ctx context.Context, tx domain.PostingTx) error) error {
	snapshot := f.copyState()
	if err := fn(ctx, &fakeTx{store: f}); err != nil {
		f.restore(snapshot)
		return err
	}
	return nil
}

type fakeState struct {
	balances        map[domain.BalanceRef]domain.Balance
	idem            map[string]domain.StoredResponse
	holds           map[ids.UUID]domain.Hold
	saved           []domain.Transaction
	published       []domain.Transaction
	holdEvents      []domain.Hold
	reversed        []domain.Transaction
	charges         []feesapi.Charge
	scheduled       map[ids.UUID]domain.ScheduledTransaction
	scheduledEvents []domain.ScheduledTransaction
}

func (f *fakeStore) copyState() fakeState {
	return fakeState{
		balances:        maps.Clone(f.balances),
		idem:            maps.Clone(f.idem),
		holds:           maps.Clone(f.holds),
		saved:           f.saved,
		published:       f.published,
		holdEvents:      f.holdEvents,
		reversed:        f.reversed,
		charges:         f.charges,
		scheduled:       maps.Clone(f.scheduled),
		scheduledEvents: f.scheduledEvents,
	}
}

func (f *fakeStore) restore(s fakeState) {
	f.balances, f.idem, f.holds, f.saved, f.published, f.holdEvents = s.balances, s.idem, s.holds, s.saved, s.published, s.holdEvents
	f.reversed, f.charges, f.scheduled, f.scheduledEvents = s.reversed, s.charges, s.scheduled, s.scheduledEvents
}

type fakeTx struct{ store *fakeStore }

func (t *fakeTx) ClaimIdempotencyKey(_ context.Context, key domain.IdempotencyKey) (*domain.StoredResponse, error) {
	if t.store.inProgress {
		return nil, errs.New(errs.IdempotencyInProgress, "")
	}
	if stored, ok := t.store.idem[key.Operation+key.Key]; ok {
		return &stored, nil
	}
	return nil, nil
}

func (t *fakeTx) SaveIdempotencyResponse(_ context.Context, key domain.IdempotencyKey, response domain.StoredResponse) error {
	t.store.idem[key.Operation+key.Key] = response
	return nil
}

func (t *fakeTx) RunInSavepoint(ctx context.Context, fn func(ctx context.Context) error) error {
	snapshot := t.store.copyState()
	if err := fn(ctx); err != nil {
		t.store.restore(snapshot)
		return err
	}
	return nil
}

func (t *fakeTx) AssessFees(_ context.Context, charge feesapi.Charge) (feesapi.Assessment, error) {
	return t.store.fees[charge.RouteCode], t.store.feeErr
}

func (t *fakeTx) ChargeFees(_ context.Context, charge feesapi.Charge) (feesapi.Assessment, error) {
	t.store.charges = append(t.store.charges, charge)
	return t.store.fees[charge.RouteCode], t.store.feeErr
}

func (t *fakeTx) CheckLedgerExists(_ context.Context, ledgerID ids.UUID) error {
	if ledgerID != t.store.ledgerID {
		return errs.New(catalogapi.ErrUnknownLedger, "")
	}
	return nil
}

func (t *fakeTx) CheckAssetsExist(_ context.Context, assets []money.Asset) error {
	for _, asset := range assets {
		if !t.store.assets[asset] {
			return errs.New(catalogapi.ErrUnknownAsset, "")
		}
	}
	return nil
}

func (t *fakeTx) LoadPostingAccounts(_ context.Context, _ ids.UUID, accountIDs []ids.UUID) (map[ids.UUID]domain.PostingAccount, error) {
	out := map[ids.UUID]domain.PostingAccount{}
	for _, id := range accountIDs {
		if a, ok := t.store.accounts[id]; ok {
			out[id] = a
		}
	}
	return out, nil
}

func (t *fakeTx) LoadRoute(_ context.Context, _ ids.UUID, code string, version int64) (catalogapi.Route, error) {
	var found *catalogapi.Route
	for i, route := range t.store.routes {
		if route.Code == code && (version == route.Version || version == 0 && (found == nil || route.Version > found.Version)) {
			found = &t.store.routes[i]
		}
	}
	if found == nil {
		return catalogapi.Route{}, errs.New(catalogapi.ErrUnknownRoute, "")
	}
	return *found, nil
}

func (t *fakeTx) LockBalances(_ context.Context, refs []domain.BalanceRef) ([]domain.Balance, error) {
	out := make([]domain.Balance, 0, len(refs))
	for _, ref := range refs {
		b, ok := t.store.balances[ref]
		if !ok {
			b = domain.Balance{Ref: ref}
		}
		out = append(out, b)
	}
	return out, nil
}

func (t *fakeTx) SaveTransaction(_ context.Context, transaction domain.Transaction, balances []domain.Balance) error {
	if t.store.failSave != nil {
		return t.store.failSave
	}
	for _, b := range balances {
		t.store.balances[b.Ref] = b
	}
	t.store.saved = append(t.store.saved, transaction)
	return nil
}

func (t *fakeTx) PublishTransactionCreated(_ context.Context, transaction domain.Transaction) error {
	t.store.published = append(t.store.published, transaction)
	return nil
}

func (t *fakeTx) LockHold(_ context.Context, holdID ids.UUID) (domain.Hold, error) {
	hold, ok := t.store.holds[holdID]
	if !ok {
		return domain.Hold{}, errs.New(errs.NotFound, "")
	}
	return hold, nil
}

func (t *fakeTx) LockNextExpiredHold(_ context.Context, now time.Time, skip []ids.UUID) (domain.Hold, bool, error) {
	var next domain.Hold
	found := false
	for _, hold := range t.store.holds {
		if hold.Status != domain.HoldStatusPending || !hold.IsExpired(now) || slices.Contains(skip, hold.ID) {
			continue
		}
		if !found || hold.ExpiresAt.Before(*next.ExpiresAt) {
			next, found = hold, true
		}
	}
	return next, found, nil
}

func (t *fakeTx) ReadOldestExpiry(_ context.Context, now time.Time) (*time.Time, error) {
	var oldest *time.Time
	for _, hold := range t.store.holds {
		if hold.Status == domain.HoldStatusPending && hold.IsExpired(now) && (oldest == nil || hold.ExpiresAt.Before(*oldest)) {
			oldest = hold.ExpiresAt
		}
	}
	return oldest, nil
}

func (t *fakeTx) InsertHold(_ context.Context, hold domain.Hold) error {
	t.store.holds[hold.ID] = hold
	return nil
}

func (t *fakeTx) UpdateHold(_ context.Context, hold domain.Hold) error {
	if t.store.holds[hold.ID].Version != hold.Version-1 {
		return errors.New("hold changed while locked")
	}
	t.store.holds[hold.ID] = hold
	return nil
}

func (t *fakeTx) PublishHoldEvent(_ context.Context, hold domain.Hold) error {
	t.store.holdEvents = append(t.store.holdEvents, hold)
	return nil
}

func buildTransfer(store *fakeStore, from, to ids.UUID, amount int64) domain.Posting {
	return domain.Posting{
		LedgerID: store.ledgerID,
		Legs: []domain.Leg{
			{AccountID: from, Direction: domain.DirectionDebit, Amount: amount, Asset: "BRL", BalanceKey: domain.DefaultBalanceKey},
			{AccountID: to, Direction: domain.DirectionCredit, Amount: amount, Asset: "BRL", BalanceKey: domain.DefaultBalanceKey},
		},
	}
}

func newUseCase(store *fakeStore) *CreateTransaction {
	return NewCreateTransaction(store, clock.NewFake(time.Date(2026, 12, 13, 18, 55, 54, 79_123_000, time.UTC)))
}

func TestCreateTransactionPostsAndPublishes(t *testing.T) {
	store := newFakeStore()
	from, to := store.addAccount(1000), store.addAccount(0)

	out, err := newUseCase(store).Execute(context.Background(), CreateTransactionInput{IdempotencyKey: "k1", Posting: buildTransfer(store, from, to, 400)})
	if err != nil {
		t.Fatal(err)
	}
	if out.Replayed {
		t.Fatal("first request marked as replayed")
	}
	entries := out.Transaction.Entries
	if len(entries) != 2 || entries[0].BalanceBefore != 1000 || entries[0].BalanceAfter != 600 || entries[0].Version != 2 ||
		entries[1].BalanceBefore != 0 || entries[1].BalanceAfter != 400 || entries[1].Version != 2 {
		t.Fatalf("unexpected entries: %+v", entries)
	}
	if !out.Transaction.CreatedAt.Equal(time.Date(2026, 12, 13, 18, 55, 54, 79_000_000, time.UTC)) {
		t.Fatalf("created_at not truncated to milliseconds: %s", out.Transaction.CreatedAt)
	}
	if len(store.saved) != 1 || len(store.published) != 1 {
		t.Fatalf("saved %d, published %d, want 1 and 1", len(store.saved), len(store.published))
	}
}

func TestCreateTransactionReplaysSameRequest(t *testing.T) {
	store := newFakeStore()
	from, to := store.addAccount(1000), store.addAccount(0)
	uc := newUseCase(store)
	in := CreateTransactionInput{IdempotencyKey: "k1", Posting: buildTransfer(store, from, to, 400)}

	first, err := uc.Execute(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	second, err := uc.Execute(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if !second.Replayed || second.Transaction.ID != first.Transaction.ID || !second.Transaction.CreatedAt.Equal(first.Transaction.CreatedAt) {
		t.Fatalf("replay differs: %+v vs %+v", second, first)
	}
	if len(store.saved) != 1 {
		t.Fatalf("saved %d transactions, want 1", len(store.saved))
	}
}

func TestCreateTransactionRefusesReusedKey(t *testing.T) {
	store := newFakeStore()
	from, to := store.addAccount(1000), store.addAccount(0)
	uc := newUseCase(store)
	if _, err := uc.Execute(context.Background(), CreateTransactionInput{IdempotencyKey: "k1", Posting: buildTransfer(store, from, to, 400)}); err != nil {
		t.Fatal(err)
	}
	_, err := uc.Execute(context.Background(), CreateTransactionInput{IdempotencyKey: "k1", Posting: buildTransfer(store, from, to, 401)})
	if !errs.HasCode(err, errs.IdempotencyKeyReused) {
		t.Fatalf("got %v, want KUMI-0008", err)
	}
}

func TestCreateTransactionReportsKeyInProgress(t *testing.T) {
	store := newFakeStore()
	store.inProgress = true
	from, to := store.addAccount(1000), store.addAccount(0)
	_, err := newUseCase(store).Execute(context.Background(), CreateTransactionInput{IdempotencyKey: "k1", Posting: buildTransfer(store, from, to, 1)})
	if !errs.HasCode(err, errs.IdempotencyInProgress) {
		t.Fatalf("got %v, want KUMI-0009", err)
	}
}

func TestCreateTransactionRequiresKey(t *testing.T) {
	store := newFakeStore()
	_, err := newUseCase(store).Execute(context.Background(), CreateTransactionInput{Posting: buildTransfer(store, ids.NewV7(), ids.NewV7(), 1)})
	if !errs.HasCode(err, errs.IdempotencyKeyRequired) {
		t.Fatalf("got %v, want KUMI-0007", err)
	}
}

func TestCreateTransactionStoresBusinessErrors(t *testing.T) {
	store := newFakeStore()
	from, to := store.addAccount(100), store.addAccount(0)
	uc := newUseCase(store)
	in := CreateTransactionInput{IdempotencyKey: "k1", Posting: buildTransfer(store, from, to, 101)}

	_, err := uc.Execute(context.Background(), in)
	if !errs.HasCode(err, domain.ErrInsufficientFunds) {
		t.Fatalf("got %v, want KURA-0001", err)
	}
	store.balances[domain.BalanceRef{AccountID: from, Asset: "BRL", Key: domain.DefaultBalanceKey}] = domain.Balance{
		Ref: domain.BalanceRef{AccountID: from, Asset: "BRL", Key: domain.DefaultBalanceKey}, Posted: 1000, Version: 1,
	}
	out, err := uc.Execute(context.Background(), in)
	if !errs.HasCode(err, domain.ErrInsufficientFunds) || !out.Replayed {
		t.Fatalf("got %v replayed=%v, want replayed KURA-0001", err, out.Replayed)
	}
	if stored := store.idem[CreateTransactionOperation+"k1"]; stored.Status != http.StatusUnprocessableEntity {
		t.Fatalf("stored status %d, want 422", stored.Status)
	}
	if len(store.saved) != 0 {
		t.Fatal("a refused transaction was saved")
	}
}

func TestCreateTransactionBusinessRules(t *testing.T) {
	store := newFakeStore()
	from, to := store.addAccount(1000), store.addAccount(0)
	blocked, closed := store.addAccount(1000), store.addAccount(0)
	store.accounts[blocked] = domain.PostingAccount{ID: blocked, NormalSide: domain.DirectionCredit, Status: domain.PostingAccountBlocked}
	store.accounts[closed] = domain.PostingAccount{ID: closed, NormalSide: domain.DirectionCredit, Status: domain.PostingAccountClosed}
	unknownLedger := buildTransfer(store, from, to, 1)
	unknownLedger.LedgerID = ids.NewV7()
	unknownAsset := buildTransfer(store, from, to, 1)
	unknownAsset.Legs[0].Asset, unknownAsset.Legs[1].Asset = "USD", "USD"

	tests := []struct {
		name    string
		posting domain.Posting
		want    errs.Definition
	}{
		{"blocked", buildTransfer(store, blocked, to, 1), catalogapi.ErrAccountBlocked},
		{"closed", buildTransfer(store, from, closed, 1), catalogapi.ErrAccountClosed},
		{"unknown account", buildTransfer(store, from, ids.NewV7(), 1), catalogapi.ErrUnknownAccount},
		{"unknown ledger", unknownLedger, catalogapi.ErrUnknownLedger},
		{"unknown asset", unknownAsset, catalogapi.ErrUnknownAsset},
		{"insufficient funds", buildTransfer(store, from, to, 1001), domain.ErrInsufficientFunds},
	}
	uc := newUseCase(store)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := uc.Execute(context.Background(), CreateTransactionInput{IdempotencyKey: tt.name, Posting: tt.posting})
			if !errs.HasCode(err, tt.want) {
				t.Fatalf("got %v, want %s", err, tt.want.Code)
			}
		})
	}
}

func TestCreateTransactionDoesNotStoreTechnicalErrors(t *testing.T) {
	store := newFakeStore()
	from, to := store.addAccount(1000), store.addAccount(0)
	store.failSave = errors.New("connection reset")

	_, err := newUseCase(store).Execute(context.Background(), CreateTransactionInput{IdempotencyKey: "k1", Posting: buildTransfer(store, from, to, 1)})
	if err == nil || errs.HasCode(err, domain.ErrInsufficientFunds) {
		t.Fatalf("got %v, want the technical error", err)
	}
	if len(store.idem) != 0 {
		t.Fatal("a technical failure was stored for replay")
	}
}

func TestCreateTransactionAppliesTwoLegsOnTheSameBalance(t *testing.T) {
	store := newFakeStore()
	a, b := store.addAccount(10), store.addAccount(0)
	posting := domain.Posting{LedgerID: store.ledgerID, Legs: []domain.Leg{
		{AccountID: a, Direction: domain.DirectionCredit, Amount: 50, Asset: "BRL", BalanceKey: domain.DefaultBalanceKey},
		{AccountID: a, Direction: domain.DirectionDebit, Amount: 60, Asset: "BRL", BalanceKey: domain.DefaultBalanceKey},
		{AccountID: b, Direction: domain.DirectionCredit, Amount: 10, Asset: "BRL", BalanceKey: domain.DefaultBalanceKey},
	}}
	out, err := newUseCase(store).Execute(context.Background(), CreateTransactionInput{IdempotencyKey: "k", Posting: posting})
	if err != nil {
		t.Fatal(err)
	}
	e := out.Transaction.Entries
	if e[0].BalanceAfter != 60 || e[1].BalanceBefore != 60 || e[1].BalanceAfter != 0 || e[0].Version != 2 || e[1].Version != 3 {
		t.Fatalf("entries on the same balance are not chained: %+v", e)
	}
}
