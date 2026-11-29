package harnesspostgres_test

import (
	"encoding/json"
	"errors"
	"testing"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness/conformance"
)

func TestSQLReservedProofOriginCannotBePreoccupied(t *testing.T) {
	for _, tc := range []struct {
		name string
		fact harness.Item
	}{
		{"malformed-cancel-origin", harness.Item{ID: "foreign-root", Kind: harness.ItemArtifact, Status: harness.ItemCompleted, ParentItemID: harness.CancellationFenceParentItemID, Payload: json.RawMessage(`{"boundary":"cancel_scope_pending","runID":"run-A"}`)}},
		{"malformed-dispatch-origin", harness.Item{ID: "foreign-dispatch-root", Kind: harness.ItemArtifact, Status: harness.ItemCompleted, ParentItemID: harness.ExecutionDispatchParentItemID, Payload: json.RawMessage(`{"phase":"handoff-start","physicalRunID":"run-A"}`)}},
		{"orphan-interaction-source", harness.Item{ID: "hinteractionitem_orphan", Kind: harness.ItemInteraction, Status: harness.ItemCompleted, Payload: json.RawMessage(`{"interactionID":"nonexistent","status":"resolved"}`)}},
		{"orphan-cancellation-completion", harness.Item{ID: "hcancelclosed_nonexistent", Kind: harness.ItemDiagnostic, Status: harness.ItemCompleted, ParentItemID: "nonexistent-origin", Payload: json.RawMessage(`{"boundary":"cancel_scope_settled"}`)}},
		{"orphan-dispatch-completion", harness.Item{ID: "hdispatchdone_nonexistent", Kind: harness.ItemDiagnostic, Status: harness.ItemCompleted, ParentItemID: "nonexistent-origin", Payload: json.RawMessage(`{"boundary":"handoff_start_returned"}`)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newStore(t)
			turn, root, _ := createWaitingInteractionFixture(t, store, tc.name)
			fact := tc.fact
			fact.TurnID = turn.ID
			var grant harness.Item
			if tc.name == "malformed-dispatch-origin" || tc.name == "orphan-dispatch-completion" {
				child := conformance.ExternalHandoffInvocation(t, store, root, tc.name)
				grant = harness.Item{ID: "original-external-grant", TurnID: turn.ID, InvocationID: child.ID, RunID: child.ExecutionRefID, Kind: harness.ItemDiagnostic, Status: harness.ItemStarted, ParentItemID: harness.ExecutionDispatchParentItemID, Payload: json.RawMessage(`{"phase":"handoff-start","physicalRunID":"` + child.ExecutionRefID + `"}`)}
				fact.InvocationID, fact.RunID = child.ID, child.ExecutionRefID
				if tc.name == "malformed-dispatch-origin" {
					fact.Payload = grant.Payload
				} else {
					fact.ID, fact.ParentItemID = sqlProofFactID("hdispatchdone", grant.ID), grant.ID
				}
			}
			if _, fresh, err := store.AppendItem(t.Context(), fact); !errors.Is(err, harness.ErrConflict) || fresh {
				t.Fatalf("SQL admitted malformed reserved authority: fresh=%t err=%v", fresh, err)
			}
			items, err := store.ListItems(t.Context(), turn.ID, 0, 50)
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range items {
				if item.ID == fact.ID {
					t.Fatal("orphan origin/completion was persisted")
				}
			}
			if grant.ID != "" {
				if _, fresh, err := store.AppendItem(t.Context(), grant); err != nil || !fresh {
					t.Fatalf("reserved attack blocked external grant: fresh=%v err=%v", fresh, err)
				}
				if _, fresh, err := store.AppendItem(t.Context(), harness.Item{ID: sqlProofFactID("hdispatchdone", grant.ID), TurnID: turn.ID, InvocationID: grant.InvocationID, RunID: grant.RunID, Kind: harness.ItemDiagnostic, Status: harness.ItemCompleted, ParentItemID: grant.ID, Payload: json.RawMessage(`{"boundary":"handoff_start_returned"}`)}); err != nil || !fresh {
					t.Fatalf("reserved attack preoccupied external receipt: fresh=%v err=%v", fresh, err)
				}
			}
		})
	}
}
