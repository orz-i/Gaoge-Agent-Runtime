package harness

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/handoff"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

// Native terminal roots plus exact external Handoff facts exercise global
// Store admission without recreating retired first-party dispatch grants.
type frozenAgentEffectFixture struct {
	store *MemoryStore
	root  Invocation
	now   time.Time
}

func newFrozenAgentEffectFixture(t *testing.T) frozenAgentEffectFixture {
	t.Helper()
	now := time.Now().UTC()
	root, child, items := originalTerminalHandoffFixture(t)
	root.Input = []byte(`{"goal":"original agent"}`)
	root.InputHash = hashInvocationBytes(root.Input)
	root.Status, root.Revision = InvocationFailed, 3
	root.CreatedAt, root.UpdatedAt = now, now
	child.Attempt, child.Revision = 1, 1
	child.CreatedAt, child.UpdatedAt = now, now
	turnID := root.TurnID
	store := NewMemoryStore()
	store.turns[turnID] = Turn{ID: turnID, SessionID: "frozen-session", HostTurn: HostRef{Kind: "turn", ID: "frozen-host-turn"}, ConfigSnapshotID: "frozen-config", Status: TurnFailed, Revision: 3, CreatedAt: now, UpdatedAt: now}
	store.invocations[root.ID] = root
	store.invocationExecutionRefs[root.ExecutionRefID] = root.ID
	store.invocations[child.ID] = child
	store.invocationExecutionRefs[child.ExecutionRefID] = child.ID

	appendItem := func(item Item) {
		item.Seq = uint64(len(store.items[turnID]) + 1)
		item.CreatedAt, item.UpdatedAt = now, now
		store.items[turnID] = append(store.items[turnID], item)
		store.itemIDs[item.ID] = item
		if item.ParentItemID != "" {
			store.itemChildren[item.ParentItemID] = append(store.itemChildren[item.ParentItemID], item)
		}
	}
	for _, item := range items {
		appendItem(item)
	}
	facts, err := (&Runner{store: store}).loadGlobalPhysicalEvidence(t.Context(), turnID)
	if err != nil {
		t.Fatal(err)
	}
	receipts := executionDispatchReceiptIndex(facts)
	for _, grantID := range []string{"grant-for-child"} {
		grant, err := store.GetItem(t.Context(), grantID)
		if err != nil {
			t.Fatal(err)
		}
		if boundary, ok := VerifiedExecutionDispatchReceipt(grant, receipts[grant.ID]); !ok || boundary != "handoff_start_returned" {
			t.Fatalf("invalid original external evidence: grant=%s boundary=%s ok=%v", grantID, boundary, ok)
		}
	}
	return frozenAgentEffectFixture{store: store, root: root, now: now}
}

func (fx frozenAgentEffectFixture) retryRoot(t *testing.T) Invocation {
	t.Helper()
	ctx, err := withOriginalKernelRetryWitness(t.Context(), fx.root, kernel.Snapshot{
		Run: kernel.Run{ID: fx.root.ExecutionRefID, Status: kernel.RunStatusFailed},
	})
	if err != nil {
		t.Fatal(err)
	}
	next, err := fx.store.RetryInvocation(ctx, fx.root.ID, fx.root.Revision, "new-agent-run", fx.now.Add(time.Second))
	if err != nil || next.Attempt != 2 || next.ExecutionRefID == fx.root.ExecutionRefID {
		t.Fatalf("original Agent retry failed: %+v err=%v", next, err)
	}
	next.Status = InvocationRunning
	next.UpdatedAt = fx.now.Add(2 * time.Second)
	next, err = fx.store.UpdateInvocation(context.Background(), next, next.Revision)
	if err != nil {
		t.Fatalf("Accepted-to-Running Agent retry denied: %v", err)
	}
	return next
}

func (fx frozenAgentEffectFixture) nextExternalGrant(t *testing.T, root Invocation) Item {
	t.Helper()
	d := handoff.Delegation{ID: "next-external", MemberID: "specialist", ChildRunID: "next-external-run", Goal: "inspect", Status: handoff.StatusQueued}
	input, hash, err := marshalInvocationValue(d)
	if err != nil {
		t.Fatal(err)
	}
	input, hash, err = sealChildRootInput(input, hash, root)
	if err != nil {
		t.Fatal(err)
	}
	parent := "next-external-parent"
	id, err := AgentInvocationID(root.TurnID, parent, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	child := Invocation{ID: id, TurnID: root.TurnID, ParentItemID: parent, ExecutionRefID: d.ChildRunID, Input: input, InputHash: hash, Status: InvocationAccepted, Attempt: 1, Revision: 1, CreatedAt: fx.now, UpdatedAt: fx.now}
	if _, fresh, err := fx.store.CreateInvocation(t.Context(), child); err != nil || !fresh {
		t.Fatalf("candidate external child: fresh=%v err=%v", fresh, err)
	}
	grant := Item{ID: "next-external-grant", TurnID: root.TurnID, InvocationID: child.ID, RunID: child.ExecutionRefID, Kind: ItemDiagnostic, Status: ItemStarted, ParentItemID: ExecutionDispatchParentItemID, Payload: json.RawMessage(`{"phase":"handoff-start","physicalRunID":"next-external-run"}`), CreatedAt: fx.now, UpdatedAt: fx.now}
	if err := ValidateHostExecutionDispatchOwner(grant, child, TurnRunning); err != nil {
		t.Fatalf("invalid external candidate: %v", err)
	}
	return grant
}

func (fx frozenAgentEffectFixture) settleExternalRejection(t *testing.T, grant Item) {
	t.Helper()
	if _, fresh, err := fx.store.AppendItem(t.Context(), grant); err != nil || !fresh {
		t.Fatalf("original external grant: fresh=%v err=%v", fresh, err)
	}
	if _, fresh, err := fx.store.AppendItem(t.Context(), Item{ID: stableID("hdispatchdone", grant.ID), TurnID: grant.TurnID, InvocationID: grant.InvocationID, RunID: grant.RunID, Kind: ItemDiagnostic, Status: ItemCompleted, ParentItemID: grant.ID, Payload: json.RawMessage(`{"boundary":"physical_dispatch_rejected"}`)}); err != nil || !fresh {
		t.Fatalf("original external rejection: fresh=%v err=%v", fresh, err)
	}
}
