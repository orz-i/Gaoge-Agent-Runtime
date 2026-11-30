package harness

import (
	"errors"
	"testing"
)

// A Host response Item cannot authorize a terminal projection for a Run.
func TestMemoryTerminalProjectionRequiresRuntimeOutcome(t *testing.T) {
	_, store, turn, owner, _, _ := rootOutputOwnedNativeFixture(t)
	response := Item{ID: "user-replied", TurnID: turn.ID, InvocationID: owner.ID, RunID: owner.ExecutionRefID,
		Kind: ItemInteraction, Status: ItemCompleted}
	terminalOwner := owner
	terminalOwner.Status = InvocationCompleted
	if _, err := store.UpdateInvocation(t.Context(), terminalOwner, owner.Revision); !errors.Is(err, ErrConflict) {
		t.Fatalf("an unverified business effect authorized Invocation terminal CAS: %v", err)
	}
	terminalTurn := turn
	terminalTurn.Status = TurnCompleted
	if _, err := store.UpdateTurn(t.Context(), terminalTurn, turn.Revision); !errors.Is(err, ErrConflict) {
		t.Fatalf("an unverified business effect authorized Turn terminal CAS: %v", err)
	}
	if _, fresh, err := store.AppendItem(t.Context(), response); err != nil || !fresh {
		t.Fatalf("original business receipt: %v", err)
	}
	// A durable continuation-completed receipt proves the callback
	// returned, not that an unrelated Kernel Run became terminal. Only
	// the original Kernel/App result caller can mint terminal projection.
	if _, err := store.UpdateInvocation(t.Context(), terminalOwner, owner.Revision); !errors.Is(err, ErrConflict) {
		t.Fatalf("business receipt alone authorized unrelated terminal Invocation: %v", err)
	}
	if _, err := store.UpdateTurn(t.Context(), terminalTurn, turn.Revision); !errors.Is(err, ErrConflict) {
		t.Fatalf("business receipt alone authorized unrelated terminal Turn: %v", err)
	}
}
