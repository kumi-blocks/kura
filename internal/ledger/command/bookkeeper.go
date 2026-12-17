package command

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/kura/internal/catalog/catalogapi"
	"github.com/kumi-blocks/kura/internal/fees/feesapi"
)

type bookkeeper struct {
	ids   *ids.Generator
	clock clock.Clock
}

func newBookkeeper(c clock.Clock) bookkeeper {
	return bookkeeper{ids: ids.NewGenerator(c), clock: c}
}

type heldAmount struct {
	ref    domain.BalanceRef
	amount int64
}

type postingDraft struct {
	posting    domain.Posting
	kind       domain.TransactionType
	holdID     ids.UUID
	reversalOf ids.UUID
	scheduled  ids.UUID
	release    *heldAmount
}

func (k bookkeeper) readNow() time.Time {
	return k.clock.Now().UTC().Truncate(time.Millisecond)
}

func (k bookkeeper) buildHeader(kind domain.TransactionType, ledgerID, holdID ids.UUID) domain.Transaction {
	return domain.Transaction{
		ID:        k.ids.MustNewV7(),
		LedgerID:  ledgerID,
		Type:      kind,
		HoldID:    holdID,
		Version:   1,
		CreatedAt: k.readNow(),
	}
}

type feeMode int

const (
	assessFees feeMode = iota
	chargeFees
)

func (k bookkeeper) resolveRoute(ctx context.Context, tx domain.PostingTx, posting domain.Posting, mode feeMode) (domain.Posting, error) {
	if posting.Route == nil {
		return posting, nil
	}
	if err := tx.CheckLedgerExists(ctx, posting.LedgerID); err != nil {
		return domain.Posting{}, err
	}
	route, err := tx.LoadRoute(ctx, posting.LedgerID, posting.Route.Code, posting.Route.Version)
	if err != nil {
		return domain.Posting{}, err
	}
	resolved, err := posting.ApplyRoute(route)
	if err != nil {
		return domain.Posting{}, err
	}
	return k.addFees(ctx, tx, resolved, *posting.Route, mode)
}

// addFees appends the fee legs of the route's fee package. Posting, commit by route, noted posting
// and simulation all come through here, so the simulation prices exactly what a posting charges.
func (k bookkeeper) addFees(ctx context.Context, tx domain.PostingTx, posting domain.Posting, call domain.RouteCall, mode feeMode) (domain.Posting, error) {
	price := tx.AssessFees
	if mode == chargeFees {
		price = tx.ChargeFees
	}
	assessment, err := price(ctx, call.BuildCharge(posting.LedgerID, k.readNow()))
	if errors.Is(err, feesapi.ErrFeeOverflow) {
		return domain.Posting{}, errs.Newf(domain.ErrAmountOverflow, "a fee of route %s overflows a 64-bit amount.", call.Code)
	}
	if err != nil {
		return domain.Posting{}, err
	}
	return posting.AppendFeeLegs(assessment), nil
}

func (k bookkeeper) preparePosting(ctx context.Context, tx domain.PostingTx, posting domain.Posting, mode feeMode) (domain.Posting, map[ids.UUID]domain.PostingAccount, error) {
	posting, routeErr := k.resolveRoute(ctx, tx, posting, mode)
	if routeErr != nil {
		return domain.Posting{}, nil, routeErr
	}
	if err := posting.Validate(); err != nil {
		return domain.Posting{}, nil, err
	}
	if err := tx.CheckLedgerExists(ctx, posting.LedgerID); err != nil {
		return domain.Posting{}, nil, err
	}
	if err := tx.CheckAssetsExist(ctx, posting.ListAssets()); err != nil {
		return domain.Posting{}, nil, err
	}
	accounts, err := loadOpenAccounts(ctx, tx, posting.LedgerID, posting.ListAccountIDs())
	if err != nil {
		return domain.Posting{}, nil, err
	}
	return posting, accounts, nil
}

func (k bookkeeper) post(ctx context.Context, tx domain.PostingTx, draft postingDraft) (domain.Transaction, []domain.Balance, error) {
	posting, accounts, err := k.preparePosting(ctx, tx, draft.posting, chargeFees)
	if err != nil {
		return domain.Transaction{}, nil, err
	}
	draft.posting = posting
	locked, err := tx.LockBalances(ctx, posting.ListBalanceRefs())
	if err != nil {
		return domain.Transaction{}, nil, err
	}
	transaction, balances, err := k.applyLegs(draft, accounts, locked)
	if err != nil {
		return domain.Transaction{}, nil, err
	}
	if err := tx.SaveTransaction(ctx, transaction, balances); err != nil {
		return domain.Transaction{}, nil, err
	}
	if err := tx.PublishTransactionCreated(ctx, transaction); err != nil {
		return domain.Transaction{}, nil, err
	}
	return transaction, balances, nil
}

func (k bookkeeper) record(ctx context.Context, tx domain.PostingTx, posting domain.Posting) (domain.Transaction, error) {
	posting, _, err := k.preparePosting(ctx, tx, posting, assessFees)
	if err != nil {
		return domain.Transaction{}, err
	}
	transaction := k.buildHeader(domain.TransactionTypeNoted, posting.LedgerID, ids.Nil)
	transaction.GroupID = posting.GroupID
	transaction.ExternalID = posting.ExternalID
	transaction.Description = posting.Description
	transaction.RouteCode = posting.RouteCode
	transaction.RouteVersion = posting.RouteVersion
	transaction.Metadata = posting.Metadata
	transaction.Entries = make([]domain.Entry, 0, len(posting.Legs))
	for seq, leg := range posting.Legs {
		transaction.Entries = append(transaction.Entries, domain.Entry{
			ID:         k.ids.MustNewV7(),
			Seq:        seq,
			AccountID:  leg.AccountID,
			Kind:       leg.ReadKind(),
			Direction:  leg.Direction,
			Amount:     leg.Amount,
			Asset:      leg.Asset,
			BalanceKey: leg.BalanceKey,
		})
	}
	if err := tx.SaveTransaction(ctx, transaction, nil); err != nil {
		return domain.Transaction{}, err
	}
	if err := tx.PublishTransactionCreated(ctx, transaction); err != nil {
		return domain.Transaction{}, err
	}
	return transaction, nil
}

func loadOpenAccounts(ctx context.Context, tx domain.PostingTx, ledgerID ids.UUID, accountIDs []ids.UUID) (map[ids.UUID]domain.PostingAccount, error) {
	accounts, err := tx.LoadPostingAccounts(ctx, ledgerID, accountIDs)
	if err != nil {
		return nil, err
	}
	for _, accountID := range accountIDs {
		account, ok := accounts[accountID]
		if !ok {
			return nil, errs.Newf(catalogapi.ErrUnknownAccount, "account %s does not exist in this ledger.", accountID)
		}
		if err := account.CheckOpen(); err != nil {
			return nil, err
		}
	}
	return accounts, nil
}

func (k bookkeeper) applyLegs(draft postingDraft, accounts map[ids.UUID]domain.PostingAccount, locked []domain.Balance) (domain.Transaction, []domain.Balance, error) {
	posting := draft.posting
	initial := make(map[domain.BalanceRef]domain.Balance, len(locked))
	current := make(map[domain.BalanceRef]domain.Balance, len(locked))
	for _, balance := range locked {
		initial[balance.Ref], current[balance.Ref] = balance, balance
	}
	transaction := k.buildHeader(draft.kind, posting.LedgerID, draft.holdID)
	transaction.ExternalID = posting.ExternalID
	transaction.Description = posting.Description
	transaction.RouteCode = posting.RouteCode
	transaction.RouteVersion = posting.RouteVersion
	transaction.ReversalOf = draft.reversalOf
	transaction.ScheduledTransactionID = draft.scheduled
	transaction.GroupID = posting.GroupID
	transaction.Metadata = posting.Metadata
	transaction.Entries = make([]domain.Entry, 0, len(posting.Legs))
	release := draft.release
	for seq, leg := range posting.Legs {
		ref := leg.Ref()
		before, ok := current[ref]
		if !ok {
			return domain.Transaction{}, nil, fmt.Errorf("balance %v was not locked", ref)
		}
		after := before
		if release != nil && release.ref == ref {
			released, err := after.ShiftOnHold(-release.amount)
			if err != nil {
				return domain.Transaction{}, nil, err
			}
			after, release = released, nil
		}
		after, err := domain.ApplyLeg(after, accounts[leg.AccountID], leg)
		if err != nil {
			return domain.Transaction{}, nil, err
		}
		current[ref] = after
		transaction.Entries = append(transaction.Entries, domain.Entry{
			ID:            k.ids.MustNewV7(),
			Seq:           seq,
			AccountID:     leg.AccountID,
			Kind:          leg.ReadKind(),
			Direction:     leg.Direction,
			Amount:        leg.Amount,
			Asset:         leg.Asset,
			BalanceKey:    leg.BalanceKey,
			BalanceBefore: before.Posted,
			BalanceAfter:  after.Posted,
			OnHoldBefore:  before.OnHold,
			OnHoldAfter:   after.OnHold,
			Version:       after.Version,
		})
	}
	if release != nil {
		return domain.Transaction{}, nil, fmt.Errorf("no leg moves the held balance %v", release.ref)
	}
	balances := make([]domain.Balance, 0, len(current))
	for _, balance := range locked {
		final := current[balance.Ref]
		if err := final.CheckFloor(accounts[balance.Ref.AccountID], initial[balance.Ref]); err != nil {
			return domain.Transaction{}, nil, err
		}
		balances = append(balances, final)
	}
	return transaction, balances, nil
}

func (k bookkeeper) moveOnHold(ctx context.Context, tx domain.PostingTx, kind domain.TransactionType, hold domain.Hold, account domain.PostingAccount, delta int64) (domain.Transaction, domain.Balance, error) {
	locked, err := tx.LockBalances(ctx, []domain.BalanceRef{hold.Ref()})
	if err != nil {
		return domain.Transaction{}, domain.Balance{}, err
	}
	if len(locked) != 1 {
		return domain.Transaction{}, domain.Balance{}, fmt.Errorf("locked %d balances for hold %s, want 1", len(locked), hold.ID)
	}
	before := locked[0]
	after, err := before.ShiftOnHold(delta)
	if err != nil {
		return domain.Transaction{}, domain.Balance{}, err
	}
	after.Version++
	if err := after.CheckFloor(account, before); err != nil {
		return domain.Transaction{}, domain.Balance{}, err
	}
	transaction := k.buildHeader(kind, hold.LedgerID, hold.ID)
	transaction.BalanceChanges = []domain.BalanceChange{{
		Ref:          after.Ref,
		Posted:       after.Posted,
		OnHoldBefore: before.OnHold,
		OnHoldAfter:  after.OnHold,
		Version:      after.Version,
	}}
	if err := tx.SaveTransaction(ctx, transaction, []domain.Balance{after}); err != nil {
		return domain.Transaction{}, domain.Balance{}, err
	}
	return transaction, after, nil
}

func loadHoldAccount(ctx context.Context, tx domain.PostingTx, hold domain.Hold) (domain.PostingAccount, error) {
	accounts, err := tx.LoadPostingAccounts(ctx, hold.LedgerID, []ids.UUID{hold.AccountID})
	if err != nil {
		return domain.PostingAccount{}, err
	}
	account, ok := accounts[hold.AccountID]
	if !ok {
		return domain.PostingAccount{}, fmt.Errorf("account %s of hold %s is missing", hold.AccountID, hold.ID)
	}
	return account, nil
}

func (k bookkeeper) cancelHold(ctx context.Context, tx domain.PostingTx, hold domain.Hold, reason domain.HoldCancelReason) (domain.Hold, error) {
	account, err := loadHoldAccount(ctx, tx, hold)
	if err != nil {
		return domain.Hold{}, err
	}
	transaction, balance, err := k.moveOnHold(ctx, tx, domain.TransactionTypeHoldCancel, hold, account, -hold.Amount)
	if err != nil {
		return domain.Hold{}, err
	}
	canceled := hold.Cancel(reason, transaction.CreatedAt, balance.Version)
	if err := tx.UpdateHold(ctx, canceled); err != nil {
		return domain.Hold{}, err
	}
	if err := tx.PublishHoldEvent(ctx, canceled); err != nil {
		return domain.Hold{}, err
	}
	return canceled, nil
}

func (k bookkeeper) expireHold(ctx context.Context, tx domain.PostingTx, hold domain.Hold) (domain.Hold, error, error) {
	canceled, err := k.cancelHold(ctx, tx, hold, domain.HoldCancelExpired)
	if err != nil {
		return domain.Hold{}, nil, err
	}
	return canceled, errs.Newf(domain.ErrHoldAlreadySettled, "Hold %s expired at %s and was canceled.", hold.ID, hold.ExpiresAt.UTC().Format(time.RFC3339Nano)), nil
}
