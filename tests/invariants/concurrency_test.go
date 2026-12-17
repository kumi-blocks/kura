//go:build integration

package invariants

import (
	"context"
	"math/rand/v2"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/kura/internal/ledger/command"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
)

const (
	repeatWorkers   = 32
	crossWorkers    = 16
	crossTransfers  = 40
	randomWorkers   = 16
	randomTransfers = 50
	randomAccounts  = 8
	randomFunding   = 5000
)

func runConcurrently(workers int, work func(worker int)) {
	start := make(chan struct{})
	var wg sync.WaitGroup
	for worker := range workers {
		wg.Go(func() {
			<-start
			work(worker)
		})
	}
	close(start)
	wg.Wait()
}

func TestConcurrentRepeatsOfOneKeyPostOnce(t *testing.T) {
	b := createBook(t, tenantA, []account{{}, {}}, "BRL")
	uc := newUseCase(postgres.WithMaxAttempts(1))
	fund(t, uc, b, b.accounts[0], 1000)
	in := command.CreateTransactionInput{IdempotencyKey: ids.NewV7().String(), Posting: buildTransfer(b, b.accounts[0], b.accounts[1], 700)}

	outs := make([]command.CreateTransactionOutput, repeatWorkers)
	results := make([]error, repeatWorkers)
	runConcurrently(repeatWorkers, func(worker int) {
		outs[worker], results[worker] = uc.Execute(b.context(), in)
	})

	var created, replayed, inProgress int
	for worker, err := range results {
		switch {
		case err == nil && !outs[worker].Replayed:
			created++
		case err == nil:
			replayed++
		case errs.HasCode(err, errs.IdempotencyInProgress):
			inProgress++
		default:
			t.Errorf("worker %d: unexpected error %v", worker, err)
		}
	}
	t.Logf("created %d, replayed %d, in progress %d", created, replayed, inProgress)
	if created != 1 {
		t.Fatalf("%d workers created the transaction, want 1", created)
	}
	again, err := uc.Execute(b.context(), in)
	if err != nil || !again.Replayed {
		t.Fatalf("repeat after the race: replayed=%v err=%v", again.Replayed, err)
	}
	if n := countLedgerTransactions(t, b); n != 2 {
		t.Fatalf("ledger has %d transactions, want 2 (funding and transfer)", n)
	}
	if got := readPosted(t, b, domain.BalanceRef{AccountID: b.accounts[1].ID, Asset: "BRL", Key: domain.DefaultBalanceKey}); got != 700 {
		t.Fatalf("receiver has %d, want 700", got)
	}
	checkInvariants(t, tenantA)
}

func TestCrossTransfersDoNotDeadlock(t *testing.T) {
	b := createBook(t, tenantA, []account{{}, {}}, "BRL")
	uc := newUseCase(postgres.WithMaxAttempts(1))
	a, c := b.accounts[0], b.accounts[1]
	fund(t, uc, b, a, 1_000_000)
	fund(t, uc, b, c, 1_000_000)

	failures := make(chan error, crossWorkers*crossTransfers)
	runConcurrently(crossWorkers, func(worker int) {
		from, to := a, c
		if worker%2 == 1 {
			from, to = c, a
		}
		for range crossTransfers {
			in := command.CreateTransactionInput{IdempotencyKey: ids.NewV7().String(), Posting: buildTransfer(b, from, to, 10)}
			if _, err := uc.Execute(b.context(), in); err != nil {
				failures <- err
			}
		}
	})
	close(failures)
	for err := range failures {
		t.Errorf("cross transfer failed (deadlock or lock conflict): %v", err)
	}
	for _, acc := range []account{a, c} {
		if got := readPosted(t, b, domain.BalanceRef{AccountID: acc.ID, Asset: "BRL", Key: domain.DefaultBalanceKey}); got != 1_000_000 {
			t.Errorf("account %s ended with %d, want 1000000", acc.ID, got)
		}
	}
	checkInvariants(t, tenantA)
}

func TestConcurrentRandomTransfersKeepInvariants(t *testing.T) {
	accounts := make([]account, randomAccounts)
	b := createBook(t, tenantA, accounts, "BRL")
	uc := newUseCase(postgres.WithMaxAttempts(1))
	for _, a := range b.accounts {
		fund(t, uc, b, a, randomFunding)
	}
	seed := readSeed(t)

	var mu sync.Mutex
	outcomes := map[string]int{}
	runConcurrently(randomWorkers, func(worker int) {
		rng := rand.New(rand.NewPCG(seed, uint64(worker)))
		for range randomTransfers {
			_, err := uc.Execute(b.context(), command.CreateTransactionInput{IdempotencyKey: ids.NewV7().String(), Posting: buildRandomTransfer(rng, b)})
			code := "ok"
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
	if outcomes["ok"] == 0 || outcomes[string(domain.ErrInsufficientFunds.Code)] == 0 {
		t.Fatalf("the run did not exercise both success and insufficient funds: %v", outcomes)
	}
	var total int64
	for _, a := range b.accounts {
		total += readPosted(t, b, domain.BalanceRef{AccountID: a.ID, Asset: "BRL", Key: domain.DefaultBalanceKey})
	}
	if total != randomAccounts*randomFunding {
		t.Errorf("accounts hold %d in total, want %d", total, randomAccounts*randomFunding)
	}
	checkInvariants(t, tenantA)
}

func buildRandomTransfer(rng *rand.Rand, b book) domain.Posting {
	payers := 1 + rng.IntN(2)
	amounts := randomAmounts(rng, payers, 1500)
	credits := splitAmount(rng, sum(amounts), 1+rng.IntN(2))
	posting := domain.Posting{LedgerID: b.ledgerID}
	for _, amount := range amounts {
		from := b.accounts[rng.IntN(len(b.accounts))]
		posting.Legs = append(posting.Legs, domain.Leg{AccountID: from.ID, Direction: domain.DirectionDebit, Amount: amount, Asset: "BRL", BalanceKey: domain.DefaultBalanceKey})
	}
	for _, amount := range credits {
		to := b.accounts[rng.IntN(len(b.accounts))]
		posting.Legs = append(posting.Legs, domain.Leg{AccountID: to.ID, Direction: domain.DirectionCredit, Amount: amount, Asset: "BRL", BalanceKey: domain.DefaultBalanceKey})
	}
	rng.Shuffle(len(posting.Legs), func(i, j int) { posting.Legs[i], posting.Legs[j] = posting.Legs[j], posting.Legs[i] })
	return posting
}

func countLedgerTransactions(t *testing.T, b book) int {
	t.Helper()
	var n int
	if err := appDB.InTx(b.context(), func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM transactions WHERE ledger_id = $1`, b.ledgerID).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}
