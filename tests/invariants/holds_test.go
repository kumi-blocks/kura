//go:build integration

package invariants

import (
	"context"
	"fmt"
	"math/rand/v2"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	catalogpg "github.com/kumi-blocks/kura/internal/catalog/adapters/postgres"
	"github.com/kumi-blocks/kura/internal/catalog/catalogapi"
	catalogcmd "github.com/kumi-blocks/kura/internal/catalog/command"
	catalogdomain "github.com/kumi-blocks/kura/internal/catalog/domain"
	"github.com/kumi-blocks/kura/internal/ledger/command"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
)

const (
	settleRaces      = 20
	settleWorkers    = 4
	holdWorkers      = 24
	holdsPerWorker   = 10
	holdFunding      = 5000
	lifecycleWorkers = 12
	lifecycleSteps   = 40
	lifecycleRoutes  = 6
	routeCommitted   = "ok_route"
)

type holdUseCases struct {
	transfer *command.CreateTransaction
	create   *command.CreateHold
	commit   *command.CommitHold
	cancel   *command.CancelHold
}

func newHoldUseCases() holdUseCases {
	store := bootstrap.NewPostingStore(appDB, postgres.WithMaxAttempts(1))
	c := clock.System()
	return holdUseCases{
		transfer: command.NewCreateTransaction(store, c),
		create:   command.NewCreateHold(store, c),
		commit:   command.NewCommitHold(store, c),
		cancel:   command.NewCancelHold(store, c),
	}
}

func (u holdUseCases) placeHold(b book, a account, amount int64) (domain.Hold, error) {
	out, err := u.create.Execute(b.context(), command.CreateHoldInput{IdempotencyKey: ids.NewV7().String(), Request: domain.HoldRequest{
		LedgerID: b.ledgerID, AccountID: a.ID, Asset: "BRL", BalanceKey: domain.DefaultBalanceKey, Amount: amount,
	}})
	return out.Hold, err
}

func (u holdUseCases) commitHold(b book, hold domain.Hold, from, to account, amount int64) error {
	posting := buildTransfer(b, from, to, amount)
	posting.LedgerID = ids.Nil
	_, err := u.commit.Execute(b.context(), command.CommitHoldInput{IdempotencyKey: ids.NewV7().String(), HoldID: hold.ID, Posting: posting})
	return err
}

func (u holdUseCases) commitHoldByRoute(b book, hold domain.Hold, code string, amount int64, accounts map[string]ids.UUID) error {
	posting := domain.Posting{Route: &domain.RouteCall{Code: code, Amount: amount, Accounts: accounts}}
	_, err := u.commit.Execute(b.context(), command.CommitHoldInput{IdempotencyKey: ids.NewV7().String(), HoldID: hold.ID, Posting: posting})
	return err
}

func (u holdUseCases) cancelHold(b book, hold domain.Hold) error {
	_, err := u.cancel.Execute(b.context(), command.CancelHoldInput{IdempotencyKey: ids.NewV7().String(), HoldID: hold.ID})
	return err
}

func TestConcurrentCommitAndCancelOfOneHoldSettleOnce(t *testing.T) {
	b := createBook(t, tenantA, []account{{}, {}}, "BRL")
	u := newHoldUseCases()
	payer, payee := b.accounts[0], b.accounts[1]
	fund(t, u.transfer, b, payer, settleRaces*100)

	for race := range settleRaces {
		hold, err := u.placeHold(b, payer, 100)
		if err != nil {
			t.Fatalf("race %d: place hold: %v", race, err)
		}
		results := make([]error, settleWorkers)
		runConcurrently(settleWorkers, func(worker int) {
			if worker%2 == 0 {
				results[worker] = u.commitHold(b, hold, payer, payee, 60+int64(worker))
				return
			}
			results[worker] = u.cancelHold(b, hold)
		})
		var won int
		for worker, err := range results {
			switch {
			case err == nil:
				won++
			case !errs.HasCode(err, domain.ErrHoldAlreadySettled):
				t.Errorf("race %d worker %d: unexpected error %v", race, worker, err)
			}
		}
		if won != 1 {
			t.Fatalf("race %d: %d settlements won, want 1", race, won)
		}
	}
	checkInvariants(t, tenantA)
}

func TestCommitNeverExceedsTheHold(t *testing.T) {
	b := createBook(t, tenantA, []account{{}, {}}, "BRL")
	u := newHoldUseCases()
	payer, payee := b.accounts[0], b.accounts[1]
	fund(t, u.transfer, b, payer, 10_000)

	rng := rand.New(rand.NewPCG(readSeed(t), 22))
	var refused int
	for range settleRaces {
		amount := 1 + rng.Int64N(500)
		hold, err := u.placeHold(b, payer, amount)
		if err != nil {
			t.Fatalf("place hold: %v", err)
		}
		take := 1 + rng.Int64N(amount*2)
		err = u.commitHold(b, hold, payer, payee, take)
		switch {
		case take <= amount && err != nil:
			t.Fatalf("commit of %d within a hold of %d failed: %v", take, amount, err)
		case take > amount && !errs.HasCode(err, domain.ErrCommitExceedsHold):
			t.Fatalf("commit of %d over a hold of %d: got %v, want KURA-0012", take, amount, err)
		case take > amount:
			refused++
			if err := u.cancelHold(b, hold); err != nil {
				t.Fatalf("cancel after refused commit: %v", err)
			}
		}
	}
	t.Logf("%d commits over the hold refused", refused)
	checkInvariants(t, tenantA)
}

func TestConcurrentHoldsNeverOverdraw(t *testing.T) {
	b := createBook(t, tenantA, []account{{}, {}}, "BRL")
	u := newHoldUseCases()
	payer, payee := b.accounts[0], b.accounts[1]
	fund(t, u.transfer, b, payer, holdFunding)
	seed := readSeed(t)

	var mu sync.Mutex
	outcomes := map[string]int{}
	runConcurrently(holdWorkers, func(worker int) {
		rng := rand.New(rand.NewPCG(seed, uint64(worker)))
		for range holdsPerWorker {
			var err error
			code := "hold"
			if worker%4 == 0 {
				code = "transfer"
				_, err = u.transfer.Execute(b.context(), command.CreateTransactionInput{IdempotencyKey: ids.NewV7().String(),
					Posting: buildTransfer(b, payer, payee, 1+rng.Int64N(100))})
			} else {
				_, err = u.placeHold(b, payer, 1+rng.Int64N(100))
			}
			if err != nil {
				code = string(errorDefinition(err).Code)
				if !errs.HasCode(err, domain.ErrInsufficientFunds) {
					t.Errorf("worker %d: unexpected error %v", worker, err)
				}
			}
			mu.Lock()
			outcomes[code]++
			mu.Unlock()
		}
	})
	t.Logf("outcomes: %v", outcomes)
	if outcomes[string(domain.ErrInsufficientFunds.Code)] == 0 {
		t.Fatalf("the run never hit insufficient funds: %v", outcomes)
	}
	posted, onHold := readPostedAndOnHold(t, b, payer)
	if posted-onHold < 0 {
		t.Fatalf("payer ended with %d available", posted-onHold)
	}
	checkInvariants(t, tenantA)
}

func TestRandomHoldLifecyclesKeepInvariants(t *testing.T) {
	b := createBook(t, tenantA, make([]account, 4), "BRL")
	u := newHoldUseCases()
	for _, a := range b.accounts {
		fund(t, u.transfer, b, a, holdFunding)
	}
	seed := readSeed(t)
	routes := createLifecycleRoutes(t, b, rand.New(rand.NewPCG(seed, 29)))

	var mu sync.Mutex
	outcomes := map[string]int{}
	runConcurrently(lifecycleWorkers, func(worker int) {
		rng := rand.New(rand.NewPCG(seed, uint64(1000+worker)))
		var pending []domain.Hold
		for range lifecycleSteps {
			code := runLifecycleStep(u, b, routes, rng, &pending)
			mu.Lock()
			outcomes[code]++
			mu.Unlock()
		}
	})
	t.Logf("outcomes: %v", outcomes)
	for code := range outcomes {
		switch code {
		case "ok", routeCommitted, string(domain.ErrInsufficientFunds.Code), string(domain.ErrCommitExceedsHold.Code):
		default:
			t.Errorf("unexpected outcome %s", code)
		}
	}
	if outcomes[routeCommitted] == 0 {
		t.Fatalf("no hold was committed by route: %v", outcomes)
	}
	checkInvariants(t, tenantA)
}

func createLifecycleRoutes(t *testing.T, b book, rng *rand.Rand) []string {
	t.Helper()
	store := catalogpg.NewStore(appDB)
	create := catalogcmd.NewCreateRoute(store, store, store, ids.NewGenerator(clock.System()))
	codes := make([]string, 0, lifecycleRoutes)
	for i := range lifecycleRoutes {
		code := fmt.Sprintf("hold.r%d", i)
		draft := catalogdomain.RouteDraft{Legs: buildHoldRouteLegs(rng, b)}
		if _, err := create.Execute(b.context(), catalogcmd.CreateRouteInput{LedgerID: b.ledgerID, Code: code, Draft: draft}); err != nil {
			t.Fatalf("create route %s: %v", code, err)
		}
		codes = append(codes, code)
	}
	return codes
}

func buildHoldRouteLegs(rng *rand.Rand, b book) []catalogapi.RouteLeg {
	leg := func(name string, direction catalogapi.LegDirection, amount catalogapi.RouteAmount) catalogapi.RouteLeg {
		return catalogapi.RouteLeg{Name: name, Direction: direction, Asset: "BRL", BalanceKey: domain.DefaultBalanceKey, Amount: amount}
	}
	payer := leg("payer", "debit", catalogapi.RouteAmount{Source: catalogapi.RouteAmountFromCall})
	payer.AccountParam = "payer"
	legs := []catalogapi.RouteLeg{payer}
	var fee catalogapi.RouteAmount
	switch rng.IntN(3) {
	case 0:
		fee = catalogapi.RouteAmount{Source: catalogapi.RouteAmountFixed, Value: 1 + rng.Int64N(20)}
	case 1:
		fee = catalogapi.RouteAmount{Source: catalogapi.RouteAmountShare, BasisPoints: 1 + rng.Int64N(300)}
	}
	if fee.Source != "" {
		feeLeg := leg("fee", "debit", fee)
		if rng.IntN(2) == 0 {
			feeLeg.AccountParam = "payer"
		} else {
			feeLeg.AccountID = b.funding.ID
		}
		revenue := leg("revenue", "credit", fee)
		revenue.AccountID = b.accounts[rng.IntN(len(b.accounts))].ID
		legs = append(legs, feeLeg, revenue)
	}
	for i, basisPoints := range splitAmount(rng, catalogapi.FullShareBasisPoints, 1+rng.IntN(3)) {
		credit := leg(fmt.Sprintf("credit_%d", i), "credit", catalogapi.RouteAmount{Source: catalogapi.RouteAmountShare, BasisPoints: basisPoints})
		if i == 0 || rng.IntN(2) == 0 {
			credit.AccountParam = "payee"
		} else {
			credit.AccountID = b.accounts[rng.IntN(len(b.accounts))].ID
		}
		legs = append(legs, credit)
	}
	return legs
}

func runLifecycleStep(u holdUseCases, b book, routes []string, rng *rand.Rand, pending *[]domain.Hold) string {
	var err error
	switch step := rng.IntN(4); {
	case step == 0 || len(*pending) == 0:
		var hold domain.Hold
		hold, err = u.placeHold(b, b.accounts[rng.IntN(len(b.accounts))], 1+rng.Int64N(800))
		if err == nil {
			*pending = append(*pending, hold)
		}
	case step == 1:
		_, err = u.transfer.Execute(b.context(), command.CreateTransactionInput{IdempotencyKey: ids.NewV7().String(),
			Posting: buildRandomTransfer(rng, b)})
	default:
		i := rng.IntN(len(*pending))
		hold := (*pending)[i]
		*pending = append((*pending)[:i], (*pending)[i+1:]...)
		if step == 2 {
			err = u.cancelHold(b, hold)
			break
		}
		amount := 1 + rng.Int64N(hold.Amount+hold.Amount/4)
		if rng.IntN(2) == 0 {
			code := routes[rng.IntN(len(routes))]
			err = u.commitHoldByRoute(b, hold, code, amount, map[string]ids.UUID{"payee": b.accounts[rng.IntN(len(b.accounts))].ID})
			if err == nil {
				return routeCommitted
			}
		} else {
			from := account{ID: hold.AccountID, NormalSide: domain.DirectionCredit}
			err = u.commitHold(b, hold, from, b.accounts[rng.IntN(len(b.accounts))], amount)
		}
		if errs.HasCode(err, domain.ErrCommitExceedsHold) {
			*pending = append(*pending, hold)
		}
	}
	if err != nil {
		return string(errorDefinition(err).Code)
	}
	return "ok"
}

func readPostedAndOnHold(t *testing.T, b book, a account) (posted, onHold int64) {
	t.Helper()
	err := appDB.InTx(b.context(), func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT posted, on_hold FROM balances WHERE account_id = $1 AND asset_code = 'BRL' AND balance_key = 'default'`, a.ID).
			Scan(&posted, &onHold)
	})
	if err != nil {
		t.Fatal(err)
	}
	return posted, onHold
}
