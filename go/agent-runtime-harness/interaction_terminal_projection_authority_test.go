package harness_test

import (
	"context"
	"encoding/json"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"testing"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

// A real native terminal snapshot cannot certify an unresolved external
// business effect. Only after its original receipt commits may Refresh
// project the completed Run, without a second native execution.
func TestIndependentTerminalRefreshRequiresOriginalExternalReceipt(t *testing.T) {
	runtime := newFeatureInvocationRuntime(t)
	backing := harness.NewMemoryStore()
	store := &auditLoseBeforeVerifiedHostReceipt{Store: backing}
	agentModel := &recordingInteractionModel{}
	agentFeature := newFeatureInvocationAgent(t, runtime, agentModel)
	handler := &auditReadOnlyInteractionReconciler{}
	handler.known.Store(true)
	runner, err := harness.NewRunner(harness.Dependencies{
		Runtime: runtime, Agent: agentFeature, Store: store, Clock: featureInvocationClock{}, Interactions: handler,
	})
	if err != nil {
		t.Fatal(err)
	}
	hostThread := harness.HostRef{Kind: testThreadKind, ID: "claim-ack-replay"}
	sid, _ := harness.SessionID(hostThread)
	hostTurn := harness.HostRef{Kind: testContextHostKind, ID: "claim-ack-replay-turn"}
	tid, _ := harness.TurnID(sid, hostTurn)
	actor := kernel.ActorRef{TenantID: testTenant, ActorID: testActor}
	thread := kernel.ThreadRef{Kind: testThreadKind, ID: hostThread.ID}
	now := featureInvocationClock{}.Now()
	seedFeatureInvocationEnvelope(t, backing, sid, tid, hostThread, hostTurn, actor, now)
	_, parentItem := seedFeatureInvocationParent(t, runtime, backing, tid, actor, thread, now)
	waiting, err := runner.RequestInteraction(t.Context(), tid, harness.RequestInteraction{
		InvocationID: featureParentInvocationID(tid), ParentItemID: parentItem,
		Key: "business-callback-known", Kind: harness.InteractionChoice, Schema: json.RawMessage("{}"),
	})
	if err != nil || len(waiting.Interactions) != 1 {
		t.Fatalf("waiting=%v", err)
	}
	i := waiting.Interactions[0]
	i.Status = harness.InteractionResolved
	i.Response = json.RawMessage("{}")
	if _, err = backing.ResolveInteraction(t.Context(), i, i.Revision); err != nil {
		t.Fatal(err)
	}
	inv, err := backing.GetInvocation(t.Context(), featureParentInvocationID(tid))
	if err != nil {
		t.Fatal(err)
	}
	inv.Status = harness.InvocationRunning
	if _, err = backing.UpdateInvocation(t.Context(), inv, inv.Revision); err != nil {
		t.Fatal(err)
	}
	turn, err := backing.GetTurn(t.Context(), tid)
	if err != nil {
		t.Fatal(err)
	}
	turn.Status = harness.TurnRunning
	if _, err = backing.UpdateTurn(t.Context(), turn, turn.Revision); err != nil {
		t.Fatal(err)
	}
	_, err = runner.ReconcileInteraction(t.Context(), tid, i.ID)
	if err == nil || !store.failed.Load() {
		t.Fatalf("must fail before receipt commit: err=%v faulted=%v", err, store.failed.Load())
	}
	// Advance the independent Kernel while the original external receipt is missing.
	baseline, loadErr := runtime.Load(t.Context(), inv.ExecutionRefID)
	if loadErr != nil {
		t.Fatal(loadErr)
	}
	independent := newFeatureInvocationAgent(t, runtime, resumeTurnModelFunc(func(context.Context, model.Request) (model.Response, error) {
		return model.Response{Content: "independent result"}, nil
	}))
	committed, mutationErr := independent.Resume(t.Context(), inv.ExecutionRefID, baseline.Run.Revision)
	if mutationErr != nil || committed.Run.Status != kernel.RunStatusCompleted {
		t.Fatalf("native completion: %+v %v", committed.Run, mutationErr)
	}
	refreshed, refreshErr := runner.Refresh(t.Context(), tid)
	if refreshErr == nil && refreshed.Turn.Status == harness.TurnCompleted {
		t.Fatal("unconfirmed physical continuation was falsely committed as terminal Turn")
	}
	persisted, persistErr := backing.GetTurn(t.Context(), tid)
	if persistErr != nil {
		t.Fatal(persistErr)
	}
	if persisted.Status == harness.TurnCompleted {
		t.Fatal("unverified external response was terminalized by read-only Refresh")
	}
	if agentModel.calls != 0 {
		t.Fatalf("independent Refresh reentered physical Model %d times", agentModel.calls)
	}
	recovered, err := runner.ReconcileInteraction(t.Context(), tid, i.ID)
	if err != nil || recovered.Turn.Status != harness.TurnCompleted || agentModel.calls != 0 {
		t.Fatalf("verified response must project actual terminal Run without replay: status=%v err=%v calls=%d", recovered.Turn.Status, err, agentModel.calls)
	}
}
