//go:build integration

package invariants

import (
	"context"
	"math/rand/v2"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/kumi-blocks/kura/internal/catalog/catalogapi"
	"github.com/kumi-blocks/kura/internal/ledger/command"
	"github.com/kumi-blocks/kura/internal/ledger/domain"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-core/go/money"
)

const propertyRounds = 400

var propertyAssets = []money.Asset{"BRL", "USD"}

type model struct {
	accounts map[ids.UUID]account
	balances map[domain.BalanceRef]int64
}

type sentRequest struct {
	key     string
	posting domain.Posting
	result  command.CreateTransactionOutput
	err     error
}

func readSeed(t *testing.T) uint64 {
	seed := uint64(time.Now().UnixNano())
	if raw := os.Getenv("INVARIANTS_SEED"); raw != "" {
		parsed, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			t.Fatalf("INVARIANTS_SEED: %v", err)
		}
		seed = parsed
	}
	t.Logf("seed %d (rerun with INVARIANTS_SEED=%d)", seed, seed)
	return seed
}

func TestRandomPostingsKeepInvariants(t *testing.T) {
	limit := int64(2000)
	b := createBook(t, tenantA, []account{
		{}, {}, {},
		{NormalSide: domain.DirectionDebit},
		{AllowOverdraft: true, OverdraftLimit: &limit},
		{NormalSide: domain.DirectionDebit, AllowOverdraft: true},
	}, propertyAssets...)
	uc := newUseCase()
	m := model{accounts: map[ids.UUID]account{}, balances: map[domain.BalanceRef]int64{}}
	for _, a := range b.accounts {
		m.accounts[a.ID] = a
	}
	m.accounts[b.funding.ID] = b.funding
	for i, a := range b.accounts[:3] {
		amount := int64(3000 * (i + 1))
		fund(t, uc, b, a, amount)
		m.balances[domain.BalanceRef{AccountID: a.ID, Asset: "BRL", Key: domain.DefaultBalanceKey}] += amount
		m.balances[domain.BalanceRef{AccountID: b.funding.ID, Asset: "BRL", Key: domain.DefaultBalanceKey}] -= amount
	}

	rng := rand.New(rand.NewPCG(readSeed(t), 0))
	var sent []sentRequest
	counts := map[string]int{}
	for round := range propertyRounds {
		if len(sent) > 0 && rng.IntN(10) == 0 {
			replayEarlierRequest(t, uc, b, rng, sent)
			counts["replay"]++
			continue
		}
		posting, want := generatePosting(rng, b, m)
		req := sentRequest{key: ids.NewV7().String(), posting: posting}
		req.result, req.err = uc.Execute(b.context(), command.CreateTransactionInput{IdempotencyKey: req.key, Posting: posting})
		if !sameOutcome(req.err, want) {
			t.Fatalf("round %d: got %v, want %q for %+v", round, req.err, want.Code, posting)
		}
		if req.err == nil {
			m.apply(posting)
		}
		counts[string(want.Code)]++
		sent = append(sent, req)
	}
	t.Logf("outcomes: %v", counts)
	if counts[""] == 0 || counts[string(domain.ErrInsufficientFunds.Code)] == 0 || counts[string(domain.ErrUnbalancedTransaction.Code)] == 0 {
		t.Fatalf("generator did not cover success, insufficient funds and unbalanced: %v", counts)
	}
	compareWithModel(t, b, m)
	checkInvariants(t, tenantA)
}

func generatePosting(rng *rand.Rand, b book, m model) (domain.Posting, errs.Definition) {
	all := append([]account{b.funding}, b.accounts...)
	posting := domain.Posting{LedgerID: b.ledgerID, ExternalID: maybeExternalID(rng)}
	for _, asset := range pickAssets(rng) {
		debits := randomAmounts(rng, 1+rng.IntN(3), 1+rng.Int64N(4000))
		credits := splitAmount(rng, sum(debits), 1+rng.IntN(3))
		for _, amount := range debits {
			posting.Legs = append(posting.Legs, domain.Leg{AccountID: all[rng.IntN(len(all))].ID, Direction: domain.DirectionDebit, Amount: amount, Asset: asset, BalanceKey: domain.DefaultBalanceKey})
		}
		for _, amount := range credits {
			posting.Legs = append(posting.Legs, domain.Leg{AccountID: all[rng.IntN(len(all))].ID, Direction: domain.DirectionCredit, Amount: amount, Asset: asset, BalanceKey: domain.DefaultBalanceKey})
		}
	}
	rng.Shuffle(len(posting.Legs), func(i, j int) { posting.Legs[i], posting.Legs[j] = posting.Legs[j], posting.Legs[i] })
	switch rng.IntN(12) {
	case 0:
		posting.Legs[rng.IntN(len(posting.Legs))].Amount++
		return posting, domain.ErrUnbalancedTransaction
	case 1:
		posting.Legs[rng.IntN(len(posting.Legs))].AccountID = ids.NewV7()
		return posting, catalogapi.ErrUnknownAccount
	}
	return posting, m.predict(posting)
}

func maybeExternalID(rng *rand.Rand) string {
	if rng.IntN(3) == 0 {
		return "ext-" + ids.NewV7().String()
	}
	return ""
}

func pickAssets(rng *rand.Rand) []money.Asset {
	if rng.IntN(4) == 0 {
		return propertyAssets
	}
	return []money.Asset{propertyAssets[rng.IntN(len(propertyAssets))]}
}

func randomAmounts(rng *rand.Rand, n int, ceiling int64) []int64 {
	out := make([]int64, n)
	for i := range out {
		out[i] = 1 + rng.Int64N(ceiling)
	}
	return out
}

func splitAmount(rng *rand.Rand, total int64, parts int) []int64 {
	parts = int(min(int64(parts), total))
	out := make([]int64, 0, parts)
	remaining := total
	for i := parts; i > 1; i-- {
		share := 1 + rng.Int64N(remaining-int64(i-1))
		out = append(out, share)
		remaining -= share
	}
	return append(out, remaining)
}

func sum(values []int64) int64 {
	var total int64
	for _, v := range values {
		total += v
	}
	return total
}

func (m model) predict(posting domain.Posting) errs.Definition {
	after := map[domain.BalanceRef]int64{}
	for _, leg := range posting.Legs {
		ref := leg.Ref()
		if _, ok := after[ref]; !ok {
			after[ref] = m.balances[ref]
		}
		after[ref] += m.signedAmount(leg)
	}
	for ref, final := range after {
		if final >= m.balances[ref] {
			continue
		}
		a := m.accounts[ref.AccountID]
		switch {
		case !a.AllowOverdraft && final < 0:
			return domain.ErrInsufficientFunds
		case a.AllowOverdraft && a.OverdraftLimit != nil && final < -*a.OverdraftLimit:
			return domain.ErrInsufficientFunds
		}
	}
	return errs.Definition{}
}

func (m model) apply(posting domain.Posting) {
	for _, leg := range posting.Legs {
		m.balances[leg.Ref()] += m.signedAmount(leg)
	}
}

func (m model) signedAmount(leg domain.Leg) int64 {
	if leg.Direction == m.accounts[leg.AccountID].NormalSide {
		return leg.Amount
	}
	return -leg.Amount
}

func replayEarlierRequest(t *testing.T, uc *command.CreateTransaction, b book, rng *rand.Rand, sent []sentRequest) {
	t.Helper()
	earlier := sent[rng.IntN(len(sent))]
	if earlier.err != nil && errs.HasCode(earlier.err, errs.Conflict) {
		return
	}
	out, err := uc.Execute(b.context(), command.CreateTransactionInput{IdempotencyKey: earlier.key, Posting: earlier.posting})
	if !out.Replayed {
		t.Fatalf("repeating key %s was not a replay: %v", earlier.key, err)
	}
	if earlier.err == nil && (err != nil || out.Transaction.ID != earlier.result.Transaction.ID) {
		t.Fatalf("replay of %s returned %v / %s, want transaction %s", earlier.key, err, out.Transaction.ID, earlier.result.Transaction.ID)
	}
	if earlier.err != nil && !sameOutcome(err, errorDefinition(earlier.err)) {
		t.Fatalf("replay of %s returned %v, want %v", earlier.key, err, earlier.err)
	}
	changed := earlier.posting
	changed.Description = "changed"
	if _, err := uc.Execute(b.context(), command.CreateTransactionInput{IdempotencyKey: earlier.key, Posting: changed}); !errs.HasCode(err, errs.IdempotencyKeyReused) {
		t.Fatalf("reusing key %s with another body returned %v, want KUMI-0008", earlier.key, err)
	}
}

func errorDefinition(err error) errs.Definition {
	if e, ok := errs.As(err); ok {
		return e.Definition()
	}
	return errs.Definition{}
}

func sameOutcome(err error, want errs.Definition) bool {
	if want.Code == "" {
		return err == nil
	}
	return errs.HasCode(err, want)
}

func compareWithModel(t *testing.T, b book, m model) {
	t.Helper()
	for ref, want := range m.balances {
		if got := readPosted(t, b, ref); got != want {
			t.Errorf("balance %v is %d, model says %d", ref, got, want)
		}
	}
}

func readPosted(t *testing.T, b book, ref domain.BalanceRef) int64 {
	t.Helper()
	var posted int64
	err := appDB.InTx(b.context(), func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT posted FROM balances WHERE account_id = $1 AND asset_code = $2 AND balance_key = $3`,
			ref.AccountID, string(ref.Asset), ref.Key).Scan(&posted)
	})
	if err != nil {
		t.Fatalf("read balance %v: %v", ref, err)
	}
	return posted
}
