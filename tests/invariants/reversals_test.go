//go:build integration

package invariants

import (
	"math/rand/v2"
	"sync"
	"testing"

	"github.com/kumi-blocks/kura/internal/ledger/command"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/money"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
)

const (
	reversalRounds       = 500
	concurrentOriginals  = 10
	reversalsPerOriginal = 8
	concurrentPool       = 8
)

type legKey struct {
	account   ids.UUID
	asset     money.Asset
	direction domain.Direction
}

type postedRecord struct {
	id        ids.UUID
	reversal  bool
	noted     bool
	remaining map[legKey]int64
	order     []legKey
}

func newPostedRecord(id ids.UUID, posting domain.Posting) *postedRecord {
	r := &postedRecord{id: id, noted: posting.Noted, remaining: map[legKey]int64{}}
	for _, leg := range posting.Legs {
		k := legKey{account: leg.AccountID, asset: leg.Asset, direction: leg.Direction}
		if _, seen := r.remaining[k]; !seen {
			r.order = append(r.order, k)
		}
		r.remaining[k] += leg.Amount
	}
	return r
}

func (r *postedRecord) isFullyReversed() bool {
	for _, left := range r.remaining {
		if left > 0 {
			return false
		}
	}
	return true
}

func buildLegFromKey(k legKey, amount int64) domain.Leg {
	return domain.Leg{AccountID: k.account, Direction: k.direction, Amount: amount, Asset: k.asset, BalanceKey: domain.DefaultBalanceKey}
}

func (r *postedRecord) pickPartialLegs(rng *rand.Rand) ([]domain.Leg, bool) {
	var pairs [][2]legKey
	for _, debit := range r.order {
		for _, credit := range r.order {
			if debit.direction == domain.DirectionDebit && credit.direction == domain.DirectionCredit && debit.asset == credit.asset &&
				r.remaining[debit] > 0 && r.remaining[credit] > 0 {
				pairs = append(pairs, [2]legKey{debit, credit})
			}
		}
	}
	if len(pairs) == 0 {
		return nil, false
	}
	pair := pairs[rng.IntN(len(pairs))]
	limit := min(r.remaining[pair[0]], r.remaining[pair[1]])
	amount := 1 + rng.Int64N(limit)
	over := rng.IntN(6) == 0
	if over {
		amount = limit + 1
	}
	return []domain.Leg{buildLegFromKey(pair[0], amount), buildLegFromKey(pair[1], amount)}, over
}

func (r *postedRecord) listRemainingLegs() []domain.Leg {
	var legs []domain.Leg
	for _, k := range r.order {
		if left := r.remaining[k]; left > 0 {
			legs = append(legs, buildLegFromKey(k, left))
		}
	}
	return legs
}

func newReversalUseCase(txOptions ...postgres.TxOption) *command.ReverseTransaction {
	return command.NewReverseTransaction(bootstrap.NewPostingStore(appDB, txOptions...), clock.System())
}

func mirrorLegs(ledgerID ids.UUID, legs []domain.Leg) domain.Posting {
	mirrored := domain.Posting{LedgerID: ledgerID, Legs: make([]domain.Leg, 0, len(legs))}
	for _, leg := range legs {
		leg.Direction = leg.Direction.Opposite()
		mirrored.Legs = append(mirrored.Legs, leg)
	}
	return mirrored
}

func TestRandomPostingsAndPartialReversalsKeepInvariants(t *testing.T) {
	limit := int64(2000)
	b := createBook(t, tenantB, []account{
		{}, {}, {},
		{NormalSide: domain.DirectionDebit},
		{AllowOverdraft: true, OverdraftLimit: &limit},
	}, propertyAssets...)
	create, reverse := newUseCase(), newReversalUseCase()
	m := model{accounts: map[ids.UUID]account{b.funding.ID: b.funding}, balances: map[domain.BalanceRef]int64{}}
	for _, a := range b.accounts {
		m.accounts[a.ID] = a
	}
	for i, a := range b.accounts[:3] {
		amount := int64(3000 * (i + 1))
		fund(t, create, b, a, amount)
		m.balances[domain.BalanceRef{AccountID: a.ID, Asset: "BRL", Key: domain.DefaultBalanceKey}] += amount
		m.balances[domain.BalanceRef{AccountID: b.funding.ID, Asset: "BRL", Key: domain.DefaultBalanceKey}] -= amount
	}

	rng := rand.New(rand.NewPCG(readSeed(t), 0))
	var posted []*postedRecord
	counts := map[string]int{}
	for round := range reversalRounds {
		if len(posted) > 0 && rng.IntN(5) < 2 {
			counts["reverse "+string(reverseRandom(t, round, rng, reverse, b, m, &posted).Code)]++
			continue
		}
		counts["post "+string(postRandom(t, round, rng, create, b, m, &posted).Code)]++
	}
	t.Logf("outcomes: %v", counts)
	for _, code := range []errs.Definition{{}, domain.ErrTransactionAlreadyReversed, domain.ErrTransactionNotReversible, domain.ErrReversalExceedsOriginal} {
		if counts["reverse "+string(code.Code)] == 0 {
			t.Fatalf("generator did not cover reversal outcome %q: %v", code.Code, counts)
		}
	}
	compareWithModel(t, b, m)
	checkInvariants(t, tenantB)
}

func postRandom(t *testing.T, round int, rng *rand.Rand, uc *command.CreateTransaction, b book, m model, posted *[]*postedRecord) errs.Definition {
	t.Helper()
	posting, want := generatePosting(rng, b, m)
	if rng.IntN(8) == 0 {
		posting.Noted = true
		if want == domain.ErrInsufficientFunds {
			want = errs.Definition{}
		}
	}
	out, err := uc.Execute(b.context(), command.CreateTransactionInput{IdempotencyKey: ids.NewV7().String(), Posting: posting})
	if !sameOutcome(err, want) {
		t.Fatalf("round %d: got %v, want %q (noted %v)", round, err, want.Code, posting.Noted)
	}
	if err == nil {
		if !posting.Noted {
			m.apply(posting)
		}
		*posted = append(*posted, newPostedRecord(out.Transaction.ID, posting))
	}
	return want
}

func reverseRandom(t *testing.T, round int, rng *rand.Rand, uc *command.ReverseTransaction, b book, m model, posted *[]*postedRecord) errs.Definition {
	t.Helper()
	target := (*posted)[rng.IntN(len(*posted))]
	var (
		legs []domain.Leg
		over bool
	)
	if rng.IntN(2) == 0 {
		legs, over = target.pickPartialLegs(rng)
	}
	toApply := legs
	if legs == nil {
		toApply = target.listRemainingLegs()
	}
	var want errs.Definition
	switch {
	case target.reversal || target.noted:
		want = domain.ErrTransactionNotReversible
	case target.isFullyReversed():
		want = domain.ErrTransactionAlreadyReversed
	case over:
		want = domain.ErrReversalExceedsOriginal
	default:
		want = m.predict(mirrorLegs(b.ledgerID, toApply))
	}
	out, err := uc.Execute(b.context(), command.ReverseTransactionInput{IdempotencyKey: ids.NewV7().String(), Request: domain.ReversalRequest{TransactionID: target.id, Legs: legs}})
	if !sameOutcome(err, want) {
		t.Fatalf("round %d: reversing %s with %+v got %v, want %q", round, target.id, legs, err, want.Code)
	}
	if err == nil {
		mirrored := mirrorLegs(b.ledgerID, toApply)
		m.apply(mirrored)
		for _, leg := range toApply {
			target.remaining[legKey{account: leg.AccountID, asset: leg.Asset, direction: leg.Direction}] -= leg.Amount
		}
		record := newPostedRecord(out.Transaction.ID, mirrored)
		record.reversal = true
		*posted = append(*posted, record)
	}
	return want
}

func TestConcurrentPartialReversalsNeverExceedTheOriginal(t *testing.T) {
	accounts := make([]account, concurrentPool)
	b := createBook(t, tenantB, accounts, "BRL")
	create := newUseCase(postgres.WithMaxAttempts(1))
	reverse := newReversalUseCase(postgres.WithMaxAttempts(1))
	for _, a := range b.accounts {
		fund(t, create, b, a, randomFunding)
	}
	const originalAmount = 1000
	type original struct {
		id       ids.UUID
		from, to account
	}
	originals := make([]original, 0, concurrentOriginals)
	for i := range concurrentOriginals {
		from, to := b.accounts[i%concurrentPool], b.accounts[(i+1)%concurrentPool]
		out, err := create.Execute(b.context(), command.CreateTransactionInput{IdempotencyKey: ids.NewV7().String(), Posting: buildTransfer(b, from, to, originalAmount)})
		if err != nil {
			t.Fatalf("transfer: %v", err)
		}
		originals = append(originals, original{id: out.Transaction.ID, from: from, to: to})
	}
	seed := readSeed(t)

	var mu sync.Mutex
	reversed := map[ids.UUID]int64{}
	outcomes := map[string]int{}
	runConcurrently(concurrentOriginals*reversalsPerOriginal, func(worker int) {
		rng := rand.New(rand.NewPCG(seed, uint64(worker)))
		o := originals[worker%concurrentOriginals]
		amount := 100 + rng.Int64N(300)
		_, err := reverse.Execute(b.context(), command.ReverseTransactionInput{IdempotencyKey: ids.NewV7().String(), Request: domain.ReversalRequest{
			TransactionID: o.id,
			Legs:          buildTransfer(b, o.from, o.to, amount).Legs,
		}})
		code := "ok"
		switch {
		case err == nil:
		case errs.HasCode(err, domain.ErrReversalExceedsOriginal), errs.HasCode(err, domain.ErrTransactionAlreadyReversed), errs.HasCode(err, domain.ErrInsufficientFunds):
			code = string(errorDefinition(err).Code)
		default:
			t.Errorf("worker %d: unexpected error %v", worker, err)
		}
		mu.Lock()
		defer mu.Unlock()
		outcomes[code]++
		if err == nil {
			reversed[o.id] += amount
		}
	})
	t.Logf("outcomes: %v", outcomes)
	for _, o := range originals {
		if reversed[o.id] > originalAmount {
			t.Errorf("transaction %s: %d reversed out of %d", o.id, reversed[o.id], originalAmount)
		}
	}
	if outcomes[string(domain.ErrReversalExceedsOriginal.Code)] == 0 {
		t.Fatalf("no reversal hit the limit: %v", outcomes)
	}
	checkInvariants(t, tenantB)
}
