package harnesspostgres_test

import (
	"errors"
	"testing"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
)

// Both physical SQL connections must reject a terminal CAS without the
// original external response receipt and the exact native terminal witness.
func TestRealPostgresTerminalProjectionRequiresExternalReceiptAndNativeWitness(t *testing.T) {
	first, second, _ := realAuthorityStorePair(t)
	interaction, owner, facts := seedSQLInteractionAuthorityFixture(t, first, "terminal_cas_second_connection")
	target := owner
	target.Status = harness.InvocationCompleted
	if _, err := second.UpdateInvocation(t.Context(), target, owner.Revision); !errors.Is(err, harness.ErrConflict) {
		t.Fatalf("second connection committed terminal Invocation without original external effect receipt: %v", err)
	}
	turn, err := second.GetTurn(t.Context(), interaction.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	completedTurn := turn
	completedTurn.Status = harness.TurnCompleted
	if _, err := second.UpdateTurn(t.Context(), completedTurn, turn.Revision); !errors.Is(err, harness.ErrConflict) {
		t.Fatalf("second connection committed terminal Turn without original external effect receipt: %v", err)
	}
	if _, fresh, err := first.AppendItem(t.Context(), facts[0]); err != nil || !fresh {
		t.Fatalf("original external receipt after a failed terminal CAS: fresh=%t err=%v", fresh, err)
	}
	// A completed Host continuation is not an independent Kernel terminal
	// Run receipt. The original elected callback must still supply its
	// private, exact terminal execution witness before either CAS commits.
	// No generic second Store connection can mint that authority from
	// the durable continuation-completed Item alone.
	if _, err := second.UpdateInvocation(t.Context(), target, owner.Revision); !errors.Is(err, harness.ErrConflict) {
		t.Fatalf("second connection fabricated Kernel terminal from Host response receipt: %v", err)
	}
	if _, err := second.UpdateTurn(t.Context(), completedTurn, turn.Revision); !errors.Is(err, harness.ErrConflict) {
		t.Fatalf("second connection fabricated Turn terminal from Host response receipt: %v", err)
	}
	persistedTurn, err := first.GetTurn(t.Context(), turn.ID)
	if err != nil || persistedTurn.Status != turn.Status || persistedTurn.Revision != turn.Revision {
		t.Fatalf("unverified terminal CAS modified original Turn: %+v err=%v", persistedTurn, err)
	}
}
