package harnesspostgres_test

import (
	"errors"
	"testing"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
)

// The same original Turn lock serializes physical Host continuation
// admission and terminal status CAS on both SQL/SQLite and PostgreSQL.
func TestSQLTerminalProjectionCASRequiresOriginalExternalReceipt(t *testing.T) {
	store, interaction, owner, proofs := newSQLInteractionAuthorityFixture(t, "terminal_projection_original_claim")
	completedOwner := owner
	completedOwner.Status = harness.InvocationCompleted
	if _, err := store.UpdateInvocation(t.Context(), completedOwner, owner.Revision); !errors.Is(err, harness.ErrConflict) {
		t.Fatalf("SQL Invocation terminalized an unverified external response: %v", err)
	}
	turn, err := store.GetTurn(t.Context(), interaction.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	completedTurn := turn
	completedTurn.Status = harness.TurnCompleted
	if _, err := store.UpdateTurn(t.Context(), completedTurn, turn.Revision); !errors.Is(err, harness.ErrConflict) {
		t.Fatalf("SQL Turn terminalized an unverified external response: %v", err)
	}
	if _, fresh, err := store.AppendItem(t.Context(), proofs[0]); err != nil || !fresh {
		t.Fatalf("original external receipt rejected: %v fresh=%v", err, fresh)
	}
	// The Host continuation receipt alone cannot authorize an
	// unrelated Kernel terminal outcome. Only a trusted original
	// terminal callback can carry the private Store CAS witness.
	if _, err := store.UpdateInvocation(t.Context(), completedOwner, owner.Revision); !errors.Is(err, harness.ErrConflict) {
		t.Fatalf("SQL accepted Kernel terminal solely from Host callback receipt: %v", err)
	}
	if _, err := store.UpdateTurn(t.Context(), completedTurn, turn.Revision); !errors.Is(err, harness.ErrConflict) {
		t.Fatalf("SQL accepted Turn terminal solely from Host callback receipt: %v", err)
	}
}
