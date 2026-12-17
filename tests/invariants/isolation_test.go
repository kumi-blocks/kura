//go:build integration

package invariants

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/kura/internal/catalog/catalogapi"
	"github.com/kumi-blocks/kura/internal/ledger/command"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

func TestTenantsDoNotSeeEachOther(t *testing.T) {
	inA := createBook(t, tenantA, []account{{}, {}}, "BRL")
	inB := createBook(t, tenantB, []account{{}, {}}, "BRL")
	uc := newUseCase()
	fund(t, uc, inA, inA.accounts[0], 500)
	fund(t, uc, inB, inB.accounts[0], 500)
	key := ids.NewV7().String()

	postedInA, err := uc.Execute(inA.context(), command.CreateTransactionInput{IdempotencyKey: key, Posting: buildTransfer(inA, inA.accounts[0], inA.accounts[1], 100)})
	if err != nil {
		t.Fatal(err)
	}
	postedInB, err := uc.Execute(inB.context(), command.CreateTransactionInput{IdempotencyKey: key, Posting: buildTransfer(inB, inB.accounts[0], inB.accounts[1], 100)})
	if err != nil || postedInB.Replayed {
		t.Fatalf("tenant B reusing tenant A's key for its own posting: replayed=%v err=%v", postedInB.Replayed, err)
	}
	out, err := uc.Execute(inB.context(), command.CreateTransactionInput{IdempotencyKey: ids.NewV7().String(), Posting: buildTransfer(inA, inA.accounts[0], inA.accounts[1], 100)})
	if out.Replayed || !errs.HasCode(err, catalogapi.ErrUnknownLedger) {
		t.Fatalf("tenant B posting on tenant A's ledger: replayed=%v err=%v, want KURA-0014", out.Replayed, err)
	}
	mixed := buildTransfer(inB, inB.accounts[0], inA.accounts[1], 100)
	if _, err := uc.Execute(inB.context(), command.CreateTransactionInput{IdempotencyKey: ids.NewV7().String(), Posting: mixed}); !errs.HasCode(err, catalogapi.ErrUnknownAccount) {
		t.Fatalf("tenant B crediting tenant A's account: %v, want KURA-0008", err)
	}

	if n := countVisible(t, inB, `SELECT count(*) FROM transactions WHERE id = $1`, postedInA.Transaction.ID); n != 0 {
		t.Fatalf("tenant B sees %d of tenant A's transactions", n)
	}
	if n := countVisible(t, inB, `SELECT count(*) FROM accounts WHERE id = $1`, inA.accounts[0].ID); n != 0 {
		t.Fatalf("tenant B sees %d of tenant A's accounts", n)
	}
	if n := countVisible(t, inA, `SELECT count(*) FROM outbox WHERE aggregate_id = $1`, postedInB.Transaction.ID.String()); n != 0 {
		t.Fatalf("tenant A sees %d of tenant B's events", n)
	}
	if n := countVisible(t, inB, `SELECT count(*) FROM outbox WHERE aggregate_id = $1`, postedInB.Transaction.ID.String()); n != 1 {
		t.Fatalf("tenant B has %d events for its transaction, want 1", n)
	}
	checkInvariants(t, tenantA)
	checkInvariants(t, tenantB)
}

func countVisible(t *testing.T, b book, query string, arg any) int {
	t.Helper()
	var n int
	if err := appDB.InTx(b.context(), func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, query, arg).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}
