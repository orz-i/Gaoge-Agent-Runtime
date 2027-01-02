package harness_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/handoff"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/runrelation"
)

var errInteractionNativeCut = errors.New("interaction fixture lost native Store reply")

type interactionNativeCutStore struct {
	*memory.Store
	before      bool
	afterCommit func()
	hit         atomic.Bool
}

func (s *interactionNativeCutStore) Commit(ctx context.Context, id string, rev uint64, m kernel.StoreMutation, a kernel.CommitAuthority) (kernel.Snapshot, bool, error) {
	for _, change := range m.Effects {
		if change.After.Kind == "interaction" && change.After.Phase == kernel.EffectConsumed && s.hit.CompareAndSwap(false, true) {
			if s.before {
				return kernel.Snapshot{}, false, errInteractionNativeCut
			}
			if _, _, err := s.Store.Commit(ctx, id, rev, m, a); err != nil {
				return kernel.Snapshot{}, false, err
			}
			if s.afterCommit != nil {
				s.afterCommit()
			}
			return kernel.Snapshot{}, false, errInteractionNativeCut
		}
	}
	return s.Store.Commit(ctx, id, rev, m, a)
}

type interactionResponseFixture struct {
	runner        *harness.Runner
	runtime       *kernel.Runtime
	turnID, runID string
	interaction   harness.Interaction
	modelCalls    *atomic.Int32
}

func newNativeInteractionFixture(t *testing.T, runs kernel.Store, handler harness.InteractionResponseHandler) interactionResponseFixture {
	t.Helper()
	rt, err := kernel.New(kernel.Dependencies{Store: runs})
	if err != nil {
		t.Fatal(err)
	}
	calls := &atomic.Int32{}
	client := resumeTurnModelFunc(func(context.Context, model.Request) (model.Response, error) {
		return model.Response{Content: "original result", Continue: calls.Add(1) == 1}, nil
	})
	loop, err := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: client})
	if err != nil {
		t.Fatal(err)
	}
	host, err := harness.NewRunner(harness.Dependencies{Runtime: rt, Agent: loop, Store: harness.NewMemoryStore(), Interactions: handler})
	if err != nil {
		t.Fatal(err)
	}
	started, err := host.StartAgentTurn(t.Context(), testStartRequest())
	root, ok := harness.TopLevelInvocation(started)
	if err != nil || !ok || started.Turn.Status != harness.TurnRunning || calls.Load() != 1 {
		t.Fatalf("original Agent did not reach its interaction boundary: %+v %v", started.Turn, err)
	}
	waiting, err := host.RequestInteraction(t.Context(), started.Turn.ID, harness.RequestInteraction{
		InvocationID: root.ID, Key: "business-choice", Kind: harness.InteractionChoice, Schema: json.RawMessage(`{}`),
		ApplicationRef: &harness.HostRef{Kind: "document", ID: "original"},
	})
	if err != nil || waiting.Turn.Status != harness.TurnWaitingInput || len(waiting.Interactions) != 1 {
		t.Fatalf("missing original interaction: %+v %v", waiting.Turn, err)
	}
	return interactionResponseFixture{host, rt, started.Turn.ID, root.ExecutionRefID, waiting.Interactions[0], calls}
}

func (f interactionResponseFixture) resolve(ctx context.Context) (harness.Snapshot, error) {
	return f.runner.ResolveInteraction(ctx, f.turnID, f.interaction.ID, harness.ResolveInteractionRequest{Response: json.RawMessage(`{"choice":"yes"}`)})
}

func (f interactionResponseFixture) reconcile(ctx context.Context) (harness.Snapshot, error) {
	return f.runner.ReconcileInteraction(ctx, f.turnID, f.interaction.ID)
}

func (f interactionResponseFixture) loadRun(t *testing.T) kernel.Snapshot {
	t.Helper()
	s, err := f.runtime.Load(t.Context(), f.runID)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestNativeInteractionReceiptCutReplaysOnlyVerifiedOutcome(t *testing.T) {
	for _, mode := range []string{"before-receipt", "lost-receipt-ack"} {
		t.Run(mode, func(t *testing.T) {
			runs := &interactionNativeCutStore{Store: memory.NewStore(), before: mode == "before-receipt"}
			handler := &auditReadOnlyInteractionReconciler{}
			f := newNativeInteractionFixture(t, runs, handler)
			resolved, err := f.resolve(t.Context())
			if !runs.hit.Load() || handler.count.Load() != 1 {
				t.Fatalf("native receipt fault missed the original handler: hit=%v handles=%d", runs.hit.Load(), handler.count.Load())
			}
			if runs.before {
				if !errors.Is(err, errInteractionNativeCut) {
					t.Fatalf("unexpected pre-commit error: %v", err)
				}
				original := f.loadRun(t)
				effect, loadErr := f.runtime.LoadEffect(t.Context(), original.Run.Frontier)
				if loadErr != nil || effect.Kind != "interaction" || effect.Phase != kernel.EffectPending || len(effect.Outcome) != 0 {
					t.Fatalf("missing exact pending operation: %+v %v", effect, loadErr)
				}
				if _, err := f.resolve(t.Context()); !errors.Is(err, harness.ErrInteractionOutcomeUnknown) {
					t.Fatalf("Resolve admitted a repeat after an unknown result: %v", err)
				}
				if _, err := f.reconcile(t.Context()); !errors.Is(err, harness.ErrInteractionOutcomeUnknown) {
					t.Fatalf("Reconcile accepted an unverified result: %v", err)
				}
				if _, err := f.runner.ResumeTurn(t.Context(), f.turnID); !errors.Is(err, harness.ErrInteractionOutcomeUnknown) {
					t.Fatalf("Resume bypassed the pending operation: %v", err)
				}
				if _, err := f.runner.Cancel(t.Context(), f.turnID, "stop unknown effect"); err == nil {
					t.Fatal("Cancel discarded a pending native operation")
				}
				projection, readErr := f.runner.Refresh(t.Context(), f.turnID)
				if readErr != nil || projection.Turn.Status != harness.TurnWaitingInput || f.modelCalls.Load() != 1 || !reflect.DeepEqual(original, f.loadRun(t)) {
					t.Fatalf("unverified result advanced the original Run or projection: %+v %v", projection.Turn, readErr)
				}
				handler.known.Store(true)
				resolved, err = f.reconcile(t.Context())
				recorded, loadErr := f.runtime.LoadEffect(t.Context(), effect.ID)
				var recordedResult harness.InteractionResponseResult
				if loadErr != nil || recorded.Phase != kernel.EffectConsumed || !reflect.DeepEqual(effect.Input, recorded.Input) ||
					json.Unmarshal(recorded.Outcome, &recordedResult) != nil ||
					!reflect.DeepEqual(recordedResult.OutputRefs, []harness.HostRef{{Kind: "decision", ID: "chosen"}}) {
					t.Fatalf("reconciliation changed the immutable response or result: %+v %v", recorded, loadErr)
				}
				if handler.reads.Load() != 2 {
					t.Fatalf("unexpected read-only verification count: %d", handler.reads.Load())
				}
			} else if handler.reads.Load() != 0 {
				t.Fatal("lost commit ACK unexpectedly called the application verifier")
			}
			if err != nil || resolved.Turn.Status != harness.TurnCompleted || f.modelCalls.Load() != 2 {
				t.Fatalf("verified operation did not resume the original Run once: %+v %v", resolved.Turn, err)
			}
			terminal := f.loadRun(t)
			for _, replay := range []func(context.Context) (harness.Snapshot, error){f.resolve, f.reconcile} {
				got, err := replay(t.Context())
				if err != nil || got.Turn.Revision != resolved.Turn.Revision || !reflect.DeepEqual(terminal, f.loadRun(t)) ||
					handler.count.Load() != 1 || f.modelCalls.Load() != 2 {
					t.Fatalf("verified response replay advanced original facts: %+v %v", got.Turn, err)
				}
			}
		})
	}
}

func TestCommittedNativeInteractionReplayLeavesExplicitResumeToCaller(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	handler := &auditReadOnlyInteractionReconciler{}
	runs := &interactionNativeCutStore{Store: memory.NewStore(), afterCommit: stop}
	f := newNativeInteractionFixture(t, runs, handler)
	if _, err := f.resolve(ctx); !errors.Is(err, context.Canceled) || !runs.hit.Load() || f.modelCalls.Load() != 1 {
		t.Fatalf("lost request did not stop after native receipt: %v models=%d", err, f.modelCalls.Load())
	}
	settled := f.loadRun(t)
	if settled.Run.Status != kernel.RunStatusRunning || settled.Run.Frontier != "" {
		t.Fatalf("native receipt did not settle original operation: %+v", settled.Run)
	}
	for _, replay := range []func(context.Context) (harness.Snapshot, error){f.resolve, f.reconcile} {
		if _, err := replay(t.Context()); err != nil || !reflect.DeepEqual(settled, f.loadRun(t)) || f.modelCalls.Load() != 1 {
			t.Fatalf("replay unexpectedly continued the original root: %v", err)
		}
	}
	resumed, err := f.runner.ResumeTurn(t.Context(), f.turnID)
	if err != nil || resumed.Turn.Status != harness.TurnCompleted || handler.count.Load() != 1 || f.modelCalls.Load() != 2 {
		t.Fatalf("explicit Resume lost the original result: %+v %v handles=%d models=%d", resumed.Turn, err, handler.count.Load(), f.modelCalls.Load())
	}
}

type interactionRootPolicySwap struct {
	*memory.Store
	rootID string
	state  json.RawMessage
}

func (s *interactionRootPolicySwap) Load(ctx context.Context, id string) (kernel.Snapshot, error) {
	current, err := s.Store.Load(ctx, id)
	if err == nil && id == s.rootID {
		current.State = s.state
	}
	return current, err
}

func TestInteractionChecksFrozenRootBeforeEffect(t *testing.T) {
	other := newRootOutputBindingFixture(t, 128, 512, false)
	changed, err := other.runs.Load(t.Context(), other.invocation.ExecutionRefID)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"root", "child"} {
		t.Run(target, func(t *testing.T) {
			runs := &interactionRootPolicySwap{Store: memory.NewStore()}
			handler := &auditReadOnlyInteractionReconciler{}
			var f interactionResponseFixture
			if target == "child" {
				var root harness.Invocation
				f, root = newNativeChildInteractionFixture(t, runs, handler)
				runs.rootID = root.ExecutionRefID
			} else {
				f = newNativeInteractionFixture(t, runs, handler)
				runs.rootID = f.runID
			}
			runs.state = changed.State
			before := f.modelCalls.Load()
			if _, err := f.resolve(t.Context()); !errors.Is(err, harness.ErrConflict) || handler.count.Load() != 0 || f.modelCalls.Load() != before {
				t.Fatalf("interaction ignored changed root: %v, handler=%d model=%d", err, handler.count.Load(), f.modelCalls.Load())
			}
		})
	}
}

func TestCommittedChildInteractionRecoveryRespectsOtherWaits(t *testing.T) {
	for _, scenario := range []string{"reconcile", "resolve-replay", "another-host-wait", "newer-child-receipt"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			handler := &auditReadOnlyInteractionReconciler{}
			runs := &interactionNativeCutStore{Store: memory.NewStore(), afterCommit: stop}
			f, root := newNativeChildInteractionFixture(t, runs, handler)
			if _, err := f.resolve(ctx); !errors.Is(err, context.Canceled) || !runs.hit.Load() {
				t.Fatalf("child response did not stop at the durable receipt: %v", err)
			}
			settled := f.loadRun(t)
			if settled.Run.Status != kernel.RunStatusRunning || settled.Run.Frontier != "" ||
				settled.Run.LogicalParentRunID != root.ExecutionRefID || f.modelCalls.Load() != 1 {
				t.Fatalf("native child crossed the interrupted boundary: %+v models=%d", settled.Run, f.modelCalls.Load())
			}
			if _, err := f.runner.Refresh(t.Context(), f.turnID); err != nil ||
				!reflect.DeepEqual(settled, f.loadRun(t)) || handler.count.Load() != 1 {
				t.Fatalf("refresh changed the original child: %v", err)
			}
			if scenario == "another-host-wait" {
				waiting, err := f.runner.RequestInteraction(t.Context(), f.turnID, harness.RequestInteraction{
					InvocationID: root.ID, Key: "root-choice", Kind: harness.InteractionChoice, Schema: json.RawMessage(`{}`),
				})
				if err != nil || interactionByKey(t, waiting, "root-choice").Status != harness.InteractionWaiting {
					t.Fatalf("could not establish the unrelated Host wait: %v", err)
				}
			}
			if scenario == "newer-child-receipt" {
				newerCtx, stopNewer := context.WithCancel(t.Context())
				defer stopNewer()
				runs.hit.Store(false)
				runs.afterCommit = stopNewer
				waiting, err := f.runner.RequestInteraction(t.Context(), f.turnID, harness.RequestInteraction{
					InvocationID: f.interaction.InvocationID, Key: "new-child-choice", Kind: harness.InteractionChoice, Schema: json.RawMessage(`{}`),
					ApplicationRef: &harness.HostRef{Kind: "document", ID: "newer"},
				})
				if err != nil {
					t.Fatal(err)
				}
				newer := f
				newer.interaction = interactionByKey(t, waiting, "new-child-choice")
				if _, err := newer.resolve(newerCtx); !errors.Is(err, context.Canceled) || !runs.hit.Load() {
					t.Fatalf("newer receipt did not commit: %v", err)
				}
				settled = f.loadRun(t)
			}
			if scenario == "another-host-wait" || scenario == "newer-child-receipt" {
				for _, replay := range []func(context.Context) (harness.Snapshot, error){f.resolve, f.reconcile} {
					if _, err := replay(t.Context()); err != nil || !reflect.DeepEqual(settled, f.loadRun(t)) || f.modelCalls.Load() != 1 || handler.reads.Load() != 0 {
						t.Fatalf("stale or blocked receipt advanced the child: %v, calls=%d", err, f.modelCalls.Load())
					}
				}
				return
			}
			recover := f.reconcile
			if scenario == "resolve-replay" {
				recover = f.resolve
			}
			reconciled, err := recover(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			after := f.loadRun(t)
			if after.Run.Status != kernel.RunStatusCompleted || f.modelCalls.Load() != 2 || handler.count.Load() != 1 || handler.reads.Load() != 0 {
				t.Fatalf("committed receipt did not continue the original child once: %+v models=%d handles=%d reads=%d",
					after.Run, f.modelCalls.Load(), handler.count.Load(), handler.reads.Load())
			}
			found := false
			for _, inv := range reconciled.Invocations {
				found = found || inv.ExecutionRefID == after.Run.ID && inv.Status == harness.InvocationCompleted
			}
			if !found {
				t.Fatalf("completed child was not projected: %+v", reconciled.Invocations)
			}
			for _, replay := range []func(context.Context) (harness.Snapshot, error){f.resolve, f.reconcile} {
				if _, err := replay(t.Context()); err != nil || !reflect.DeepEqual(after, f.loadRun(t)) || f.modelCalls.Load() != 2 || handler.count.Load() != 1 {
					t.Fatalf("response replay advanced a completed child: %v", err)
				}
			}
		})
	}
}

func newNativeChildInteractionFixture(t *testing.T, runs kernel.Store, handler harness.InteractionResponseHandler) (interactionResponseFixture, harness.Invocation) {
	t.Helper()
	rt, err := kernel.New(kernel.Dependencies{Store: runs})
	if err != nil {
		t.Fatal(err)
	}
	calls := &atomic.Int32{}
	client := resumeTurnModelFunc(func(_ context.Context, request model.Request) (model.Response, error) {
		if strings.HasPrefix(request.RunID, "hchild_") {
			return model.Response{Content: "child result", Continue: calls.Add(1) == 1}, nil
		}
		return model.Response{Content: "root is still running", Continue: true}, nil
	})
	loop, err := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: client})
	if err != nil {
		t.Fatal(err)
	}
	handoffs, err := handoff.New(handoff.Config{Local: loop})
	if err != nil {
		t.Fatal(err)
	}
	relations, err := runrelation.New(memory.NewRunRelationStore(), delegationTestClock{})
	if err != nil {
		t.Fatal(err)
	}
	store := harness.NewMemoryStore()
	host, err := harness.NewRunner(harness.Dependencies{
		Runtime: rt, Agent: loop, Store: store, Interactions: handler, Handoffs: handoffs,
		Relations: relations, DelegationPolicy: testDelegationPolicyChain{},
	})
	if err != nil {
		t.Fatal(err)
	}
	started, err := host.StartAgentTurn(t.Context(), testStartRequest())
	root, ok := harness.TopLevelInvocation(started)
	if err != nil || !ok || started.Turn.Status != harness.TurnRunning {
		t.Fatalf("root is not running: %+v %v", started.Turn, err)
	}
	delegated, err := host.Delegate(t.Context(), started.Turn.ID, harness.DelegateRequest{MemberID: "specialist", Goal: "child interaction"})
	if err != nil || delegated.Delegation.Status != handoff.StatusRunning {
		t.Fatalf("native child is not running: %+v %v", delegated.Delegation, err)
	}
	child, err := store.GetInvocationByExecutionRefID(t.Context(), delegated.Delegation.ChildRunID)
	if err != nil {
		t.Fatal(err)
	}
	waiting, err := host.RequestInteraction(t.Context(), started.Turn.ID, harness.RequestInteraction{
		InvocationID: child.ID, Key: "child-choice", Kind: harness.InteractionChoice, Schema: json.RawMessage(`{}`),
		ApplicationRef: &harness.HostRef{Kind: "document", ID: "original"},
	})
	if err != nil || waiting.Turn.Status != harness.TurnWaitingInput {
		t.Fatalf("missing native child interaction: %+v %v", waiting.Turn, err)
	}
	return interactionResponseFixture{host, rt, started.Turn.ID, child.ExecutionRefID, interactionByKey(t, waiting, "child-choice"), calls}, root
}

type concurrentInteractionVerifier struct {
	auditReadOnlyInteractionReconciler
	entered chan struct{}
	release chan struct{}
}

func (h *concurrentInteractionVerifier) ReconcileInteractionResponse(ctx context.Context, response harness.InteractionResponseContext) (harness.InteractionResponseResult, bool, error) {
	h.entered <- struct{}{}
	select {
	case <-h.release:
		return h.auditReadOnlyInteractionReconciler.ReconcileInteractionResponse(ctx, response)
	case <-ctx.Done():
		return harness.InteractionResponseResult{}, false, ctx.Err()
	}
}

func TestConcurrentNativeInteractionVerificationNeverDoubleResumes(t *testing.T) {
	handler := &concurrentInteractionVerifier{entered: make(chan struct{}, 2), release: make(chan struct{})}
	handler.known.Store(true)
	runs := &interactionNativeCutStore{Store: memory.NewStore(), before: true}
	f := newNativeInteractionFixture(t, runs, handler)
	if _, err := f.resolve(t.Context()); !errors.Is(err, errInteractionNativeCut) {
		t.Fatalf("did not admit original response with unresolved receipt: %v", err)
	}
	results := make(chan error, 2)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for range 2 {
		go func() { _, err := f.reconcile(ctx); results <- err }()
	}
	for range 2 {
		select {
		case <-handler.entered:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	close(handler.release)
	var successes int
	for range 2 {
		if err := <-results; err == nil {
			successes++
		} else if !errors.Is(err, kernel.ErrConflict) && !errors.Is(err, kernel.ErrExecutionConflict) {
			t.Fatalf("competing reconciliation produced unexpected error: %v", err)
		}
	}
	after := f.loadRun(t)
	if successes == 0 || after.Run.Status != kernel.RunStatusCompleted || handler.count.Load() != 1 || handler.reads.Load() != 2 || f.modelCalls.Load() != 2 {
		t.Fatalf("concurrency split the native continuation: success=%d run=%+v handlers=%d reads=%d models=%d",
			successes, after.Run, handler.count.Load(), handler.reads.Load(), f.modelCalls.Load())
	}
}
