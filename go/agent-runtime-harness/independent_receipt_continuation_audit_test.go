package harness_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
)

func TestReauditVerifiedInteractionReconcileIdempotency(t *testing.T) {
	runtime := newFeatureInvocationRuntime(t)
	store := harness.NewMemoryStore()
	agentModel := &recordingInteractionModel{}
	agentFeature := newFeatureInvocationAgent(t, runtime, agentModel)
	handler := &auditReadOnlyInteractionReconciler{}
	handler.known.Store(true)
	runner, err := harness.NewRunner(harness.Dependencies{Runtime: runtime, Agent: agentFeature, Store: store, Clock: featureInvocationClock{}, Interactions: handler})
	if err != nil {
		t.Fatal(err)
	}
	now := featureInvocationClock{}.Now()
	hostThread := harness.HostRef{Kind: testThreadKind, ID: "reconcile-idempotence-root"}
	sid, err := harness.SessionID(hostThread)
	if err != nil {
		t.Fatal(err)
	}
	hostTurn := harness.HostRef{Kind: testContextHostKind, ID: "reconcile-idempotence-turn"}
	tid, err := harness.TurnID(sid, hostTurn)
	if err != nil {
		t.Fatal(err)
	}
	actor := kernel.ActorRef{TenantID: testTenant, ActorID: testActor}
	thread := kernel.ThreadRef{Kind: testThreadKind, ID: hostThread.ID}
	seedFeatureInvocationEnvelope(t, store, sid, tid, hostThread, hostTurn, actor, now)
	_, parentItemID := seedFeatureInvocationParent(t, runtime, store, tid, actor, thread, now)
	waiting, err := runner.RequestInteraction(t.Context(), tid, harness.RequestInteraction{InvocationID: featureParentInvocationID(tid), ParentItemID: parentItemID, Key: "recoverable-idempotence", Kind: harness.InteractionChoice, Schema: json.RawMessage("{}")})
	if err != nil || len(waiting.Interactions) != 1 {
		t.Fatalf("setup=%v", err)
	}
	i, err := store.GetInteraction(t.Context(), waiting.Interactions[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	i.Status = harness.InteractionResolved
	i.Response = json.RawMessage("{}")
	if _, err = store.ResolveInteraction(t.Context(), i, i.Revision); err != nil {
		t.Fatal(err)
	}
	inv, err := store.GetInvocation(t.Context(), featureParentInvocationID(tid))
	if err != nil {
		t.Fatal(err)
	}
	inv.Status = harness.InvocationRunning
	if _, err = store.UpdateInvocation(t.Context(), inv, inv.Revision); err != nil {
		t.Fatal(err)
	}
	turn, err := store.GetTurn(t.Context(), tid)
	if err != nil {
		t.Fatal(err)
	}
	turn.Status = harness.TurnRunning
	if _, err = store.UpdateTurn(t.Context(), turn, turn.Revision); err != nil {
		t.Fatal(err)
	}
	first, firstErr := runner.ReconcileInteraction(t.Context(), tid, i.ID)
	if firstErr != nil || first.Turn.Status != harness.TurnRunning || agentModel.calls != 1 {
		t.Fatalf("first verified continuation failed: err=%v turn=%s modelCalls=%d", firstErr, first.Turn.Status, agentModel.calls)
	}
	_, secondErr := runner.ReconcileInteraction(t.Context(), tid, i.ID)
	if secondErr != nil || agentModel.calls != 1 {
		t.Fatalf("duplicate verified callback was not read-only: err=%v modelCalls=%d", secondErr, agentModel.calls)
	}
}

type auditBlockingModel struct {
	entered chan struct{}
	release chan struct{}
	calls   atomic.Int32
}

func (a *auditBlockingModel) Generate(context.Context, model.Request) (model.Response, error) {
	a.calls.Add(1)
	a.entered <- struct{}{}
	<-a.release
	return model.Response{Content: "continue", Continue: true}, nil
}
func TestReauditConcurrentVerifiedReconcileDoubleResumesRootAgent(t *testing.T) {
	runtime := newFeatureInvocationRuntime(t)
	store := harness.NewMemoryStore()
	feature := &auditBlockingModel{entered: make(chan struct{}, 2), release: make(chan struct{})}
	handler := &auditReadOnlyInteractionReconciler{}
	handler.known.Store(true)
	runner, err := harness.NewRunner(harness.Dependencies{Runtime: runtime, Agent: newFeatureInvocationAgent(t, runtime, feature), Store: store, Clock: featureInvocationClock{}, Interactions: handler})
	if err != nil {
		t.Fatal(err)
	}
	now := featureInvocationClock{}.Now()
	hostThread := harness.HostRef{Kind: testThreadKind, ID: "concurrent-reconcile-root"}
	sid, _ := harness.SessionID(hostThread)
	hostTurn := harness.HostRef{Kind: testContextHostKind, ID: "concurrent-reconcile-turn"}
	tid, _ := harness.TurnID(sid, hostTurn)
	actor := kernel.ActorRef{TenantID: testTenant, ActorID: testActor}
	thread := kernel.ThreadRef{Kind: testThreadKind, ID: hostThread.ID}
	seedFeatureInvocationEnvelope(t, store, sid, tid, hostThread, hostTurn, actor, now)
	_, parentItemID := seedFeatureInvocationParent(t, runtime, store, tid, actor, thread, now)
	waiting, err := runner.RequestInteraction(t.Context(), tid, harness.RequestInteraction{InvocationID: featureParentInvocationID(tid), ParentItemID: parentItemID, Key: "reconcile-dual-run", Kind: harness.InteractionChoice, Schema: json.RawMessage("{}")})
	if err != nil {
		t.Fatal(err)
	}
	i, err := store.GetInteraction(t.Context(), waiting.Interactions[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	i.Status = harness.InteractionResolved
	i.Response = json.RawMessage("{}")
	if _, err = store.ResolveInteraction(t.Context(), i, i.Revision); err != nil {
		t.Fatal(err)
	}
	inv, err := store.GetInvocation(t.Context(), featureParentInvocationID(tid))
	if err != nil {
		t.Fatal(err)
	}
	inv.Status = harness.InvocationRunning
	if _, err = store.UpdateInvocation(t.Context(), inv, inv.Revision); err != nil {
		t.Fatal(err)
	}
	current, err := store.GetTurn(t.Context(), tid)
	if err != nil {
		t.Fatal(err)
	}
	current.Status = harness.TurnRunning
	if _, err = store.UpdateTurn(t.Context(), current, current.Revision); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	go func() {
		_, e := runner.ReconcileInteraction(context.Background(), tid, i.ID)
		done <- e
	}()
	select {
	case <-feature.entered:
	case err := <-done:
		close(feature.release)
		t.Fatalf("first native resume failed: %v", err)
	case <-time.After(5 * time.Second):
		close(feature.release)
		t.Fatal("native resume did not start")
	}
	go func() {
		_, e := runner.ReconcileInteraction(context.Background(), tid, i.ID)
		done <- e
	}()
	twice := false
	select {
	case <-feature.entered:
		twice = true
	case <-time.After(400 * time.Millisecond):
	}
	close(feature.release)
	e1, e2 := <-done, <-done
	if twice || feature.calls.Load() != 1 {
		t.Fatalf("multiple concurrent reconciliations dispatched Agent.Resume: calls=%d errors=%v,%v", feature.calls.Load(), e1, e2)
	}
	if e1 != nil || e2 != nil {
		t.Fatalf("unexpected concurrent continuation errors: first=%v second=%v", e1, e2)
	}
}

type auditLoseBeforeVerifiedHostReceipt struct {
	harness.Store
	failed atomic.Bool
}

func (s *auditLoseBeforeVerifiedHostReceipt) AppendItem(ctx context.Context, item harness.Item) (harness.Item, bool, error) {
	if item.Kind == harness.ItemDiagnostic && strings.Contains(string(item.Payload), "host_response_verified") && s.failed.CompareAndSwap(false, true) {
		return harness.Item{}, false, errors.New("injected failure before Host receipt commit")
	}
	return s.Store.AppendItem(ctx, item)
}
func TestReauditLostExternalReceiptACKExplicitNativeResume(t *testing.T) {
	runtime := newFeatureInvocationRuntime(t)
	backing := harness.NewMemoryStore()
	store := &auditLoseVerifiedHostReceiptACK{Store: backing}
	agentModel := &recordingInteractionModel{}
	agentFeature := newFeatureInvocationAgent(t, runtime, agentModel)
	handler := &auditReadOnlyInteractionReconciler{}
	handler.known.Store(true)
	runner, err := harness.NewRunner(harness.Dependencies{Runtime: runtime, Agent: agentFeature, Store: store, Clock: featureInvocationClock{}, Interactions: handler})
	if err != nil {
		t.Fatal(err)
	}
	now := featureInvocationClock{}.Now()
	hostThread := harness.HostRef{Kind: testThreadKind, ID: "lost-continuation-ack"}
	sid, _ := harness.SessionID(hostThread)
	hostTurn := harness.HostRef{Kind: testContextHostKind, ID: "lost-continuation-ack-turn"}
	tid, _ := harness.TurnID(sid, hostTurn)
	actor := kernel.ActorRef{TenantID: testTenant, ActorID: testActor}
	thread := kernel.ThreadRef{Kind: testThreadKind, ID: hostThread.ID}
	seedFeatureInvocationEnvelope(t, backing, sid, tid, hostThread, hostTurn, actor, now)
	_, parentItemID := seedFeatureInvocationParent(t, runtime, backing, tid, actor, thread, now)
	waiting, err := runner.RequestInteraction(t.Context(), tid, harness.RequestInteraction{InvocationID: featureParentInvocationID(tid), ParentItemID: parentItemID, Key: "lost-ack", Kind: harness.InteractionChoice, Schema: json.RawMessage("{}")})
	if err != nil {
		t.Fatal(err)
	}
	interaction := waiting.Interactions[0]
	interaction.Status = harness.InteractionResolved
	interaction.Response = json.RawMessage("{}")
	if _, err = backing.ResolveInteraction(t.Context(), interaction, interaction.Revision); err != nil {
		t.Fatal(err)
	}
	invocation, err := backing.GetInvocation(t.Context(), featureParentInvocationID(tid))
	if err != nil {
		t.Fatal(err)
	}
	invocation.Status = harness.InvocationRunning
	if _, err = backing.UpdateInvocation(t.Context(), invocation, invocation.Revision); err != nil {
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
	if _, err = runner.ReconcileInteraction(t.Context(), tid, interaction.ID); err == nil || !store.failed.Load() {
		t.Fatalf("post-commit claim ACK fault was not injected: err=%v faulted=%v", err, store.failed.Load())
	}
	if agentModel.calls != 0 {
		t.Fatalf("continuation ran despite uncertain claim commit: calls=%d", agentModel.calls)
	}
	restarted, err := harness.NewRunner(harness.Dependencies{Runtime: runtime, Agent: agentFeature, Store: store, Clock: featureInvocationClock{}, Interactions: handler})
	if err != nil {
		t.Fatal(err)
	}
	_, err = restarted.ReconcileInteraction(t.Context(), tid, interaction.ID)
	if err != nil || agentModel.calls != 0 {
		t.Fatalf("receipt replay entered native execution: err=%v calls=%d", err, agentModel.calls)
	}
	if _, err = restarted.ResumeTurn(t.Context(), tid); err != nil || agentModel.calls != 1 {
		t.Fatalf("native recovery: err=%v calls=%d", err, agentModel.calls)
	}
	requireHostReceiptWithoutContinuationClaim(t, backing, tid)
}
