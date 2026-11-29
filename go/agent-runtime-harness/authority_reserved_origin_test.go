package harness

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestMemoryReservedProofOriginCannotBePreoccupied(t *testing.T) {
	for _, tc := range []struct {
		name string
		fact Item
	}{
		{"malformed-cancel-origin", Item{ID: "foreign-root", TurnID: "turn-A", Kind: ItemArtifact, Status: ItemCompleted, ParentItemID: CancellationFenceParentItemID, Payload: json.RawMessage(`{"boundary":"cancel_scope_pending","runID":"run-A"}`)}},
		{"malformed-dispatch-origin", Item{ID: "foreign-dispatch-root", TurnID: "turn-A", Kind: ItemArtifact, Status: ItemCompleted, ParentItemID: ExecutionDispatchParentItemID, Payload: json.RawMessage(`{"phase":"handoff-start","physicalRunID":"run-A"}`)}},
		{"orphan-interaction-source", Item{ID: "hinteractionitem_orphan", TurnID: "turn-A", Kind: ItemInteraction, Status: ItemCompleted, Payload: json.RawMessage(`{"interactionID":"nonexistent","status":"resolved"}`)}},
		{"orphan-cancellation-completion", Item{ID: stableID("hcancelclosed", "nonexistent-origin"), TurnID: "turn-A", Kind: ItemDiagnostic, Status: ItemCompleted, ParentItemID: "nonexistent-origin", Payload: json.RawMessage(`{"boundary":"cancel_scope_settled"}`)}},
		{"orphan-dispatch-completion", Item{ID: stableID("hdispatchdone", "nonexistent-origin"), TurnID: "turn-A", Kind: ItemDiagnostic, Status: ItemCompleted, ParentItemID: "nonexistent-origin", Payload: json.RawMessage(`{"boundary":"handoff_start_returned"}`)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := NewMemoryStore()
			fact := tc.fact
			var grant Item
			if tc.name == "malformed-dispatch-origin" || tc.name == "orphan-dispatch-completion" {
				fx := newFrozenAgentEffectFixture(t)
				root := fx.retryRoot(t)
				grant = fx.nextExternalGrant(t, root)
				store = fx.store
				fact.TurnID, fact.InvocationID, fact.RunID = grant.TurnID, grant.InvocationID, grant.RunID
				if tc.name == "malformed-dispatch-origin" {
					fact.Payload = grant.Payload
				} else {
					fact.ID, fact.ParentItemID = stableID("hdispatchdone", grant.ID), grant.ID
				}
			}
			if _, created, err := store.AppendItem(t.Context(), fact); !errors.Is(err, ErrConflict) || created {
				t.Fatalf("reserved proof namespace admitted a noncanonical origin/completion: created=%t err=%v", created, err)
			}
			if _, err := store.GetItem(t.Context(), fact.ID); !errors.Is(err, ErrNotFound) {
				t.Fatalf("invalid proof entered ledger: %v", err)
			}
			if grant.ID != "" {
				if _, fresh, err := store.AppendItem(t.Context(), grant); err != nil || !fresh {
					t.Fatalf("reserved attack blocked original external grant: fresh=%v err=%v", fresh, err)
				}
				if _, fresh, err := store.AppendItem(t.Context(), Item{ID: stableID("hdispatchdone", grant.ID), TurnID: grant.TurnID, InvocationID: grant.InvocationID, RunID: grant.RunID, Kind: ItemDiagnostic, Status: ItemCompleted, ParentItemID: grant.ID, Payload: json.RawMessage(`{"boundary":"handoff_start_returned"}`)}); err != nil || !fresh {
					t.Fatalf("reserved attack preoccupied external receipt: fresh=%v err=%v", fresh, err)
				}
			}
		})
	}
}
