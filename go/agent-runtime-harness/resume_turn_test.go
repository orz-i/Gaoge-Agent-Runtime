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
	interactionadapter "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/adapters/interaction"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	runtimecontext "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/context"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/interaction"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/plugin"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

var errResumeTurnInterrupted = errors.New("interrupted after committed model intent")

type resumeTurnModelFunc func(context.Context, model.Request) (model.Response, error)

func (fn resumeTurnModelFunc) Generate(ctx context.Context, request model.Request) (model.Response, error) {
	return fn(ctx, request)
}

type resumeTurnClock struct{ now time.Time }

func (clock *resumeTurnClock) Now() time.Time {
	return clock.now
}
func newResumeTurnClock() *resumeTurnClock {
	return &resumeTurnClock{now: time.Date(2026, 10, 24, 10, 0, 0, 0, time.UTC)}
}

type resumeTurnFaultStore struct {
	*memory.Store
	failed atomic.Bool
}

func (store *resumeTurnFaultStore) Commit(commitCtx context.Context, commitID string, commitRev uint64, commitMutation kernel.StoreMutation, commitAuth kernel.CommitAuthority) (kernel.Snapshot, bool, error) {
	// The logical request is already frozen. Interrupt before the original
	// Effect admission writes so the restarted Agent can still send it once.
	for _, change := range commitMutation.Effects {
		if change.Before == nil && change.After.Kind == "model" && store.failed.CompareAndSwap(false, true) {
			return kernel.Snapshot{}, false, errResumeTurnInterrupted
		}
	}
	return store.Store.Commit(commitCtx, commitID, commitRev, commitMutation, commitAuth)
}

func newResumeTurnHarness(t *testing.T, store kernel.Store, sessionStore harness.Store, provider model.Client, clock *resumeTurnClock, configure func(*agent.Dependencies)) (*harness.Runner, *kernel.Runtime) {
	t.Helper()
	runtime, err := kernel.New(kernel.Dependencies{Store: store, Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	dependencies := agent.Dependencies{Runtime: runtime, Model: provider, Clock: clock, PrepareModelRequest: harness.MaterializeContextWindowRequest}
	if configure != nil {
		configure(&dependencies)
	}
	direct, err := agent.NewRunner(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	host, err := harness.NewRunner(harness.Dependencies{Runtime: runtime, Agent: direct, Store: sessionStore, Clock: clock, Context: runtimecontext.NewManager(runtimecontext.Dependencies{}), Catalog: dependencies.Catalog})
	if err != nil {
		t.Fatal(err)
	}
	return host, runtime
}
func resumeTurnSessionOptions() harness.SessionOptions {
	return harness.SessionOptions{HostThread: harness.HostRef{Kind: "conversation", ID: "resume-session"}, Actor: kernel.ActorRef{TenantID: "tenant", ActorID: "owner"}, Thread: kernel.ThreadRef{Kind: "conversation", ID: "resume-session"}, Config: harness.ConfigSnapshot{AgentSpec: harness.AgentSpec{MaxModelOutputTokens: 128, Model: "fixture", Instructions: "frozen session instructions"}}, Transcript: harness.TranscriptSourceFunc(func(_ context.Context, _, turn harness.HostRef, prompt string) (*harness.ContextSeed, error) {
		return contextSeed("frozen host evidence", contextEntry("source-"+turn.ID, turn.ID, model.RoleUser, prompt, true)), nil
	})}
}
func mustResumeSession(t *testing.T, host *harness.Runner, options harness.SessionOptions) *harness.SessionClient {
	t.Helper()
	session, err := host.OpenSession(options)
	if err != nil {
		t.Fatal(err)
	}
	return session
}
func TestSessionResumeReusesFrozenIntentWithoutTranscriptOrPreparation(t *testing.T) {
	t.Parallel()
	base := memory.NewStore()
	store := harness.NewMemoryStore()
	clock := newResumeTurnClock()
	faulty := &resumeTurnFaultStore{Store: base}
	firstProvider := &multiContextCaptureModel{}
	first, _ := newResumeTurnHarness(t, faulty, store, firstProvider, clock, nil)
	options := resumeTurnSessionOptions()
	options.Config.MaxModelOutputTokens = 256
	session := mustResumeSession(t, first, options)
	_, err := session.Prompt(t.Context(), "turn", "finish the original task")
	if !errors.Is(err, errResumeTurnInterrupted) || len(firstProvider.requests) != 0 {
		t.Fatalf("expected committed intent before dispatch: error=%v calls=%d", err, len(firstProvider.requests))
	}
	pending, err := session.Load(t.Context(), "turn")
	if err != nil || pending.Turn.Status != harness.TurnRunning {
		t.Fatalf("pending Turn unavailable: %+v error=%v", pending.Turn, err)
	}
	root, ok := harness.TopLevelInvocation(pending)
	if !ok {
		t.Fatal("missing root invocation")
	}
	preparationCalls := 0
	provider := &multiContextCaptureModel{}
	restarted, runtime := newResumeTurnHarness(t, base, store, provider, clock, func(dependencies *agent.Dependencies) {
		dependencies.PrepareModelRequest = func(context.Context, model.Request) (model.Request, error) {
			preparationCalls++
			return model.Request{}, errors.New("pending request must not be prepared again")
		}
	})
	options.Transcript = nil
	options.Config.Instructions = "changed settings must not replace the frozen request"
	options.Config.MaxModelOutputTokens = 4096
	reopened := mustResumeSession(t, restarted, options)
	done, err := reopened.Resume(t.Context(), "turn")
	if err != nil || done.Turn.Status != harness.TurnCompleted || len(provider.requests) != 1 || preparationCalls != 0 {
		t.Fatalf("resume: status=%s error=%v calls=%d prepare=%d", done.Turn.Status, err, len(provider.requests), preparationCalls)
	}
	completedRoot, ok := harness.TopLevelInvocation(done)
	if !ok || completedRoot.ID != root.ID || completedRoot.ExecutionRefID != root.ExecutionRefID || completedRoot.Attempt != 1 || completedRoot.Status != harness.InvocationCompleted {
		t.Fatalf("root identity or projection changed: before=%+v after=%+v", root, completedRoot)
	}
	if done.Output == nil || !strings.Contains(string(done.Output.Content), "answer") {
		t.Fatalf("missing root terminal output: %+v", done.Output)
	}
	assertPersistedModelHash(t, runtime, done, provider.requests[0])
	if provider.requests[0].MaxOutputTokens != 256 || done.Config.MaxModelOutputTokens != 256 {
		t.Fatalf("reopen replaced the frozen output ceiling: request=%d config=%d", provider.requests[0].MaxOutputTokens, done.Config.MaxModelOutputTokens)
	}
	again, err := reopened.Resume(t.Context(), "turn")
	if err != nil || again.Turn.Revision != done.Turn.Revision || len(provider.requests) != 1 {
		t.Fatalf("terminal resume was not idempotent: turn=%+v error=%v calls=%d", again.Turn, err, len(provider.requests))
	}
}
func TestSessionResumeRestoresContextAndChecksOwnerWithoutTranscript(t *testing.T) {
	t.Parallel()
	base := memory.NewStore()
	store := harness.NewMemoryStore()
	clock := newResumeTurnClock()
	first, _ := newResumeTurnHarness(t, base, store, resumeTurnModelFunc(func(context.Context, model.Request) (model.Response, error) {
		return model.Response{Content: "checkpoint reached", Continue: true}, nil
	}), clock, nil)
	options := resumeTurnSessionOptions()
	options.Config.MaxModelOutputTokens = 192
	pending, err := mustResumeSession(t, first, options).Prompt(t.Context(), "turn", "preserve the evidence")
	if err != nil || pending.Turn.Status != harness.TurnRunning {
		t.Fatalf("expected running pause: %+v error=%v", pending.Turn, err)
	}
	provider := &multiContextCaptureModel{}
	restarted, _ := newResumeTurnHarness(t, base, store, provider, clock, nil)
	options.Transcript = nil
	options.Config.MaxModelOutputTokens = 2048
	for _, actor := range []kernel.ActorRef{{TenantID: "other", ActorID: "owner"}, {TenantID: "tenant", ActorID: "other"}} {
		foreignOptions := options
		foreignOptions.Actor = actor
		_, err = mustResumeSession(t, restarted, foreignOptions).Resume(t.Context(), "turn")
		if !errors.Is(err, harness.ErrConflict) || len(provider.requests) != 0 {
			t.Fatalf("foreign actor resumed Turn: actor=%+v error=%v calls=%d", actor, err, len(provider.requests))
		}
	}
	reopened := mustResumeSession(t, restarted, options)
	if _, err = reopened.Load(t.Context(), "turn"); err != nil {
		t.Fatal(err)
	}
	if _, err = reopened.Refresh(t.Context(), "turn"); err != nil || len(provider.requests) != 0 {
		t.Fatalf("refresh dispatched: error=%v calls=%d", err, len(provider.requests))
	}
	if _, err = reopened.Prompt(t.Context(), "new-turn", "cannot start without a source"); !errors.Is(err, harness.ErrInvalidRequest) {
		t.Fatalf("missing transcript was accepted for Prompt: %v", err)
	}
	done, err := reopened.Resume(t.Context(), "turn")
	if err != nil || done.Turn.Status != harness.TurnCompleted || len(provider.requests) != 1 {
		t.Fatalf("resume after pause: status=%s error=%v calls=%d", done.Turn.Status, err, len(provider.requests))
	}
	messages := provider.requests[0].Messages
	if provider.requests[0].MaxOutputTokens != 192 {
		t.Fatalf("next sampling lost the original output ceiling: %d", provider.requests[0].MaxOutputTokens)
	}
	if len(messages) < 2 || !strings.Contains(model.TextValue(messages[0].Content), "frozen session instructions") || !strings.Contains(model.TextValue(messages[0].Content), "frozen host evidence") {
		t.Fatalf("persisted root Context was not restored: %+v", messages)
	}
}

type resumeTurnErrorModel struct {
	cause error
	zero  bool
	calls int
}

func (resumer *resumeTurnErrorModel) Generate(context.Context, model.Request) (model.Response, error) {
	resumer.calls++
	if resumer.zero {
		return model.Response{}, resumer.cause
	}
	return model.Response{Content: "partial response", Continue: true}, resumer.cause
}
func TestResumeTurnPreservesExecutionErrorAndReadableSnapshot(t *testing.T) {
	t.Parallel()
	for _, zero := range []bool{false, true} {
		name := "model-response"
		if zero {
			name = "zero-model-response"
		}
		t.Run(name, func(t *testing.T) {
			clock := newResumeTurnClock()
			store := harness.NewMemoryStore()
			host, runtime := newResumeTurnHarness(t, memory.NewStore(), store, resumeTurnModelFunc(func(context.Context, model.Request) (model.Response, error) {
				return model.Response{Content: "pause", Continue: true}, nil
			}), clock, nil)
			pending, err := host.StartAgentTurn(t.Context(), testStartRequest())
			if err != nil || pending.Turn.Status != harness.TurnRunning {
				t.Fatalf("start: turn=%+v error=%v", pending.Turn, err)
			}
			cause := errors.Join(kernel.ErrConflict, errors.New("execution ownership changed"))
			resumer := &resumeTurnErrorModel{cause: cause, zero: zero}
			native, err := agent.NewRunner(agent.Dependencies{Runtime: runtime, Model: resumer, Clock: clock})
			if err != nil {
				t.Fatal(err)
			}
			restarted, err := harness.NewRunner(harness.Dependencies{Runtime: runtime, Agent: native, Store: store, Clock: clock})
			if err != nil {
				t.Fatal(err)
			}
			observed, err := restarted.ResumeTurn(t.Context(), pending.Turn.ID)
			if !errors.Is(err, cause) || !errors.Is(err, kernel.ErrConflict) || observed.Turn.ID != pending.Turn.ID || observed.Turn.Status != harness.TurnRunning || resumer.calls != 1 {
				t.Fatalf("execution error was retried, hidden, or lost state: turn=%+v error=%v calls=%d", observed.Turn, err, resumer.calls)
			}
		})
	}
}
func TestResumeTurnDoesNotResolveApprovalOrGrantBudget(t *testing.T) {
	t.Parallel()
	t.Run("approval", func(t *testing.T) {
		host, config := newApprovalHarness(t)
		waiting := startApprovalHarness(t, host, config)
		checkpoint := latestApprovalCheckpoint(t, waiting)
		again, err := host.ResumeTurn(t.Context(), waiting.Turn.ID)
		if err != nil || again.Turn.Revision != waiting.Turn.Revision || latestApprovalCheckpoint(t, again) != checkpoint {
			t.Fatalf("approval changed during resume: turn=%+v error=%v", again.Turn, err)
		}
		assertHarnessApprovalWait(t, again, 1)
	})
	t.Run("budget", func(t *testing.T) {
		host, runtime, direct, provider := testAutoHarness(t, 1)
		request := testStartRequest()
		request.CallAllowance = &agent.CallAllowance{LLMCalls: 1}
		paused, err := host.StartAgentTurn(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		paused = resumeAutoSegments(t, host, runtime, direct, paused)
		if paused.Turn.Status != harness.TurnPausedBudget {
			t.Fatalf("expected exhausted allowance: %+v", paused.Turn)
		}
		again, err := host.ResumeTurn(t.Context(), paused.Turn.ID)
		if err != nil || again.Turn.Status != harness.TurnPausedBudget || again.Turn.Revision != paused.Turn.Revision || provider.calls != 1 {
			t.Fatalf("resume widened budget: turn=%+v error=%v calls=%d", again.Turn, err, provider.calls)
		}
	})
}
func TestResumeTurnDrivesCommittedControlDespiteStaleProjection(t *testing.T) {
	t.Parallel()
	t.Run("approval", func(t *testing.T) {
		store := harness.NewMemoryStore()
		clock := newResumeTurnClock()
		provider := &approvalTestModel{}
		var controller *agent.Runner
		host, runtime := newResumeTurnHarness(t, memory.NewStore(), store, provider, clock, func(dependencies *agent.Dependencies) {
			approvals, err := interaction.New(dependencies.Runtime)
			if err != nil {
				t.Fatal(err)
			}
			policy, err := harness.NewFrozenApprovalPolicy(store)
			if err != nil {
				t.Fatal(err)
			}
			registry := newApprovalTestRegistry(t)
			dependencies.Catalog, dependencies.Executor = registry, registry
			dependencies.Approvals = interactionadapter.New(approvals)
			dependencies.ApprovalPolicies = []plugin.ApprovalPolicy{policy}
			dependencies.DeferResumption = true
			controller, err = agent.NewRunner(*dependencies)
			if err != nil {
				t.Fatal(err)
			}
		})
		waiting := startApprovalHarness(t, host, harness.ConfigSnapshot{ToolPolicies: []harness.ToolPolicySnapshot{{Key: approvalTestToolKey, DefinitionVersion: "v1", ApprovalCapability: approvalTestCapabilityPerCall, ApprovalMode: "always"}}, AgentSpec: harness.AgentSpec{MaxModelOutputTokens: 128, ToolKeys: []string{approvalTestToolKey}}})
		checkpoint := latestApprovalCheckpoint(t, waiting)
		root, _ := harness.TopLevelInvocation(waiting)
		current, err := runtime.Load(t.Context(), root.ExecutionRefID)
		if err != nil {
			t.Fatal(err)
		}
		resolved, err := controller.ResolveApproval(t.Context(), current.Run.ID, current.Run.Revision, plugin.ApprovalResponse{Decision: plugin.ApprovalApprove})
		if err != nil || resolved.Run.Status != kernel.RunStatusRunning || provider.calls != 1 {
			t.Fatalf("deferred approval dispatched: run=%+v error=%v calls=%d", resolved.Run, err, provider.calls)
		}
		stale, err := host.Load(t.Context(), waiting.Turn.ID)
		if err != nil || stale.Turn.Status != harness.TurnWaitingInput {
			t.Fatalf("expected stale waiting projection: turn=%+v error=%v", stale.Turn, err)
		}
		next, err := host.ResumeTurn(t.Context(), waiting.Turn.ID)
		if err != nil || next.Turn.Status != harness.TurnWaitingInput || provider.calls != 2 || latestApprovalCheckpoint(t, next) == checkpoint {
			t.Fatalf("first Resume did not consume the resolved approval: turn=%+v error=%v calls=%d", next.Turn, err, provider.calls)
		}
	})
	t.Run("allowance", func(t *testing.T) {
		host, runtime, direct, provider := testAutoHarness(t, 1)
		request := testStartRequest()
		request.CallAllowance = &agent.CallAllowance{LLMCalls: 1}
		paused, err := host.StartAgentTurn(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		paused = resumeAutoSegments(t, host, runtime, direct, paused)
		root, _ := harness.TopLevelInvocation(paused)
		current, err := runtime.Load(t.Context(), root.ExecutionRefID)
		if err != nil {
			t.Fatal(err)
		}
		granted, err := direct.GrantCallAllowance(t.Context(), current.Run.ID, current.Run.Revision, agent.CallAllowance{LLMCalls: 1})
		if err != nil || granted.Run.Status != kernel.RunStatusRunning || provider.calls != 1 {
			t.Fatalf("allowance grant dispatched: run=%+v error=%v calls=%d", granted.Run, err, provider.calls)
		}
		stale, err := host.Load(t.Context(), paused.Turn.ID)
		if err != nil || stale.Turn.Status != harness.TurnPausedBudget {
			t.Fatalf("expected stale allowance projection: turn=%+v error=%v", stale.Turn, err)
		}
		done, err := host.ResumeTurn(t.Context(), paused.Turn.ID)
		if err != nil || done.Turn.Status != harness.TurnCompleted || provider.calls != 2 {
			t.Fatalf("first Resume did not consume the committed allowance: turn=%+v error=%v calls=%d", done.Turn, err, provider.calls)
		}
	})
}

type resumeTurnRetryError struct{}

func (resumeTurnRetryError) Error() string {
	return "retryable provider failure"
}
func (resumeTurnRetryError) Retryable() bool {
	return true
}
func TestResumeTurnDoesNotReplayRetryableErrorAfterModelDispatch(t *testing.T) {
	t.Parallel()
	clock := newResumeTurnClock()
	base := memory.NewStoreWithExecutionClock(clock)
	store := harness.NewMemoryStore()
	calls := 0
	provider := resumeTurnModelFunc(func(context.Context, model.Request) (model.Response, error) {
		calls++
		return model.Response{}, resumeTurnRetryError{}
	})
	host, runtime := newResumeTurnHarness(t, base, store, provider, clock, nil)
	pending, startErr := host.StartAgentTurn(t.Context(), testStartRequest())
	if startErr == nil || calls != 1 {
		t.Fatalf("dispatched error must remain unknown: %v calls=%d", startErr, calls)
	}
	root, _ := harness.TopLevelInvocation(pending)
	before, err := runtime.Load(t.Context(), root.ExecutionRefID)
	if err != nil {
		t.Fatal(err)
	}
	restarted, _ := newResumeTurnHarness(t, base, store, provider, clock, nil)
	for _, advance := range []time.Duration{0, 24 * time.Hour} {
		clock.now = clock.now.Add(advance)
		_, err = restarted.ResumeTurn(t.Context(), pending.Turn.ID)
		if err == nil || calls != 1 {
			t.Fatalf("retryable provider error replayed after %s: %v calls=%d", advance, err, calls)
		}
		after, loadErr := runtime.Load(t.Context(), root.ExecutionRefID)
		if loadErr != nil || after.Run.Revision != before.Run.Revision || string(after.State) != string(before.State) {
			t.Fatalf("unknown dispatch changed: %+v %v", after.Run, loadErr)
		}
	}
}

type interleavedResumeStore struct {
	*memory.Store
	onResume func()
}

func (s *interleavedResumeStore) AcquireExecution(ctx context.Context, request kernel.ExecutionAcquireRequest) (kernel.ExecutionLease, error) {
	if s.onResume != nil {
		f := s.onResume
		s.onResume = nil
		f()
	}
	return s.Store.AcquireExecution(ctx, request)
}

// A Ready delivery may finish the original Agent before the competing
// native admission transaction takes the Run lock.
func TestResumeTurnRejectsStaleDispatchWithoutHidingOriginalResult(t *testing.T) {
	clock := newResumeTurnClock()
	store := &interleavedResumeStore{Store: memory.NewStoreWithExecutionClock(clock)}
	calls := 0
	provider := resumeTurnModelFunc(func(context.Context, model.Request) (model.Response, error) {
		calls++
		return model.Response{Content: "original result", Continue: calls == 1}, nil
	})
	var deps agent.Dependencies
	host, rt := newResumeTurnHarness(t, store, harness.NewMemoryStore(), provider, clock, func(d *agent.Dependencies) { deps = *d })
	start, err := host.StartAgentTurn(t.Context(), testStartRequest())
	if err != nil || start.Turn.Status != harness.TurnRunning {
		t.Fatalf("initial yield: %s %v", start.Turn.Status, err)
	}
	root, _ := harness.TopLevelInvocation(start)
	ready, err := agent.NewRunner(deps)
	if err != nil {
		t.Fatal(err)
	}
	current, err := rt.Load(t.Context(), root.ExecutionRefID)
	if err != nil {
		t.Fatal(err)
	}
	for _, wakeup := range []struct {
		run      string
		revision uint64
	}{
		{root.ExecutionRefID, current.Run.Revision + 1},
		{"different-root", current.Run.Revision},
	} {
		if _, staleErr := host.ResumeTurnAtRevision(t.Context(), start.Turn.ID, wakeup.run, wakeup.revision); !errors.Is(staleErr, kernel.ErrConflict) {
			t.Fatalf("obsolete wakeup entered the current root: %v", staleErr)
		}
	}
	store.onResume = func() {
		current, loadErr := rt.Load(t.Context(), root.ExecutionRefID)
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		result, resumeErr := ready.Resume(t.Context(), root.ExecutionRefID, current.Run.Revision)
		if resumeErr != nil || result.Run.Status != kernel.RunStatusCompleted {
			t.Fatalf("original Agent continuation: %s %v", result.Run.Status, resumeErr)
		}
	}
	if _, err = host.ResumeTurnAtRevision(t.Context(), start.Turn.ID, root.ExecutionRefID, current.Run.Revision); !errors.Is(err, kernel.ErrTerminal) || errors.Is(err, harness.ErrExecutionOutcomeUnknown) {
		t.Fatalf("unexpected competing resume outcome: %v", err)
	}
	final, err := host.Refresh(t.Context(), start.Turn.ID)
	if err != nil || final.Turn.Status != harness.TurnCompleted || calls != 2 {
		t.Fatalf("original result hidden: turn=%s modelCalls=%d err=%v", final.Turn.Status, calls, err)
	}
	completed, err := rt.Load(t.Context(), root.ExecutionRefID)
	if err != nil {
		t.Fatal(err)
	}
	view, err := agent.ViewState(completed)
	if err != nil || len(view.ModelInvocations) != 2 {
		t.Fatalf("native continuation did not preserve both model attempts: %v", err)
	}
	effect, err := rt.LoadEffect(t.Context(), view.ModelInvocations[1].ID)
	if err != nil || effect.Phase != kernel.EffectConsumed || effect.RunID != root.ExecutionRefID {
		t.Fatalf("native continuation did not consume the original receipt: %+v %v", effect, err)
	}
}

func TestResumeTurnDoesNotReplayUnknownNativeToolOutcome(t *testing.T) {
	t.Parallel()
	clock := newResumeTurnClock()
	base := memory.NewStoreWithExecutionClock(clock)
	store := harness.NewMemoryStore()
	toolCalls := 0
	registry, err := tools.NewRegistry([]tools.Registration{{Definition: tools.Definition{Key: "external", Name: "external", InputSchema: json.RawMessage(`{"type":"object"}`)}, Handler: tools.HandlerFunc(func(_ context.Context, request tools.ExecutionRequest) (tools.ExecutionResult, error) {
		toolCalls++
		return tools.ExecutionResult{Content: json.RawMessage(`{"started":true}`), Receipt: tools.Receipt{ExecutionID: request.Call.ID, Disposition: tools.ReceiptDispositionPending}}, nil
	})}})
	if err != nil {
		t.Fatal(err)
	}
	provider := resumeTurnModelFunc(func(context.Context, model.Request) (model.Response, error) {
		return model.Response{ToolCalls: []tools.Call{{ID: "external-call", ToolKey: "external", Arguments: json.RawMessage(`{}`)}}}, nil
	})
	makeHost := func(owner string) *harness.Runner {
		host, _ := newResumeTurnHarness(t, base, store, provider, clock, func(dependencies *agent.Dependencies) {
			dependencies.Catalog, dependencies.Executor = registry, registry
			dependencies.RunExecution = &agent.RunExecution{OwnerID: owner, LeaseDuration: 5 * time.Minute}
		})
		return host
	}
	first := makeHost("first-owner")
	request := testStartRequest()
	request.Config.ToolKeys = []string{"external"}
	pending, err := first.StartAgentTurn(t.Context(), request)
	if err != nil || pending.Turn.Status != harness.TurnRunning || toolCalls != 1 {
		t.Fatalf("external call did not pause: turn=%+v error=%v calls=%d", pending.Turn, err, toolCalls)
	}
	root, _ := harness.TopLevelInvocation(pending)
	blocked, err := makeHost("fresh-owner").ResumeTurn(t.Context(), pending.Turn.ID)
	if !errors.Is(err, agent.ErrToolOutcomeUnknown) || blocked.Turn.Status != harness.TurnRunning || toolCalls != 1 {
		t.Fatalf("unknown external effect was replayed: turn=%+v error=%v calls=%d", blocked.Turn, err, toolCalls)
	}
	current, _ := harness.TopLevelInvocation(blocked)
	if current.ID != root.ID || current.ExecutionRefID != root.ExecutionRefID || current.Attempt != root.Attempt {
		t.Fatalf("unknown outcome caused a new attempt: before=%+v after=%+v", root, current)
	}
}
