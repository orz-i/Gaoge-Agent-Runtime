package conformance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	interactionadapter "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/adapters/interaction"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/interaction"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/jsoncontract"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/plugin"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

type nativeEffectStoreFactory func(*testing.T) (kernel.Store, func() kernel.Store)

// RunNativeEffectSuite verifies the Agent and Store contract before dispatch,
// after an unknown external outcome, and after reopening durable storage.
func RunNativeEffectSuite(t *testing.T, factory nativeEffectStoreFactory) {
	t.Run("tool-retry-exhaustion", func(t *testing.T) { runNativeToolRetryExhaustionClosesOriginalEffect(t, factory) })
	t.Run("tool-admission-cancel", func(t *testing.T) { runNativeToolNoSendCanRequeue(t, factory) })
	t.Run("tool-original-receipt", func(t *testing.T) { runOriginalToolRecovery(t, factory) })
	t.Run("tool-effect-identity", func(t *testing.T) { runNativeToolEffectIdentity(t, factory) })
	t.Run("external-input", func(t *testing.T) { runNativeExternalInputRetainsUnknownUntilOriginalEvidence(t, factory) })
	t.Run("commit-boundaries", func(t *testing.T) { runNativeEffectCommitBoundaries(t, factory) })
	t.Run("cancellation-and-children", func(t *testing.T) { runNativeEffectCancellationRaceAndChildren(t, factory) })
	t.Run("child-origin", func(t *testing.T) { runChildOrigin(t, factory) })
	t.Run("approval", func(t *testing.T) { runNativeApproval(t, factory) })
	t.Run("original-effect-recovery", func(t *testing.T) { runNativeEffectCutover(t, factory) })
}

type nativeModel func(context.Context, model.Request) (model.Response, error)

func (f nativeModel) Generate(c context.Context, r model.Request) (model.Response, error) {
	return f(c, r)
}

type nativeCommitFault struct {
	kernel.Store
	mu        sync.Mutex
	phase     kernel.EffectPhase
	kind      string
	after     bool
	beforeAck func()
	fired     bool
}

func (s *nativeCommitFault) Commit(ctx context.Context, id string, rev uint64, m kernel.StoreMutation, a kernel.CommitAuthority) (kernel.Snapshot, bool, error) {
	s.mu.Lock()
	fault := false
	if !s.fired {
		for _, c := range m.Effects {
			if c.After.Phase == s.phase && (s.kind == "" || c.After.Kind == s.kind) {
				fault = true
				s.fired = true
				break
			}
		}
	}
	s.mu.Unlock()
	if fault && !s.after && s.beforeAck == nil {
		return kernel.Snapshot{}, false, errors.New("native commit rejected before write")
	}
	out, revoked, err := s.Store.Commit(ctx, id, rev, m, a)
	if fault && err == nil && s.beforeAck != nil {
		s.beforeAck()
	}
	if fault && s.after && err == nil {
		return out, revoked, errors.New("native commit ACK lost")
	}
	return out, revoked, err
}

func runNativeToolRetryExhaustionClosesOriginalEffect(t *testing.T, factory nativeEffectStoreFactory) {
	store, reopen := factory(t)
	rt, err := kernel.New(kernel.Dependencies{Store: store})
	if err != nil {
		t.Fatal(err)
	}
	attempts := 0
	reg, err := tools.NewRegistry([]tools.Registration{{
		Definition: tools.Definition{Key: "retry", Name: "Retryable write", InputSchema: json.RawMessage(`{"type":"object"}`)},
		Handler: tools.HandlerFunc(func(_ context.Context, request tools.ExecutionRequest) (tools.ExecutionResult, error) {
			attempts++
			return tools.RetryableNoEffectResult(request.Call.ID, tools.NewRetryableExecutionError(errors.New("verify prerequisite before write")))
		}),
	}})
	if err != nil {
		t.Fatal(err)
	}
	client := nativeModel(func(context.Context, model.Request) (model.Response, error) {
		return model.Response{ToolCalls: []tools.Call{{ID: "retry-call", ToolKey: "retry", Arguments: json.RawMessage(`{}`)}}}, nil
	})
	loop, err := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: client, Catalog: reg, Executor: reg,
		Execution: agent.ExecutionPolicy{Tool: agent.CallPolicy{MaxAttempts: 2, InitialBackoff: time.Millisecond}}})
	if err != nil {
		t.Fatal(err)
	}
	start := nativeRequest("retry-exhaustion")
	start.ToolKeys = []string{"retry"}
	_, err = loop.StartRun(t.Context(), start)
	if !errors.Is(err, agent.ErrToolFailure) || attempts != 2 {
		t.Fatalf("bounded attempts=%d err=%v", attempts, err)
	}
	store = reopen()
	failed, err := store.Load(t.Context(), start.ID)
	if err != nil || failed.Run.Status != kernel.RunStatusFailed || failed.Run.ErrorCode != "agent.tool_retry_exhausted" || failed.Run.Frontier != "" {
		t.Fatalf("known exhausted retries left a pending Run: %+v %v", failed.Run, err)
	}
	effect, err := store.LoadEffect(t.Context(), budget.ToolReservationID(start.ID, "retry-call"))
	var outcome struct{ Result tools.ExecutionResult }
	if err != nil || effect.Phase != kernel.EffectConsumed || json.Unmarshal(effect.Outcome, &outcome) != nil || outcome.Result.Receipt.Disposition != tools.ReceiptDispositionRejected {
		t.Fatalf("original no-effect receipt missing: %+v %v", effect, err)
	}
}

func runNativeToolNoSendCanRequeue(t *testing.T, factory nativeEffectStoreFactory) {
	for _, lostACK := range []bool{false, true} {
		t.Run(fmt.Sprintf("lost-ack=%t", lostACK), func(t *testing.T) {
			store, reopen := factory(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			fault := &nativeCommitFault{Store: store, phase: kernel.EffectPending, kind: "tool", after: lostACK, beforeAck: cancel}
			toolCalls, modelCalls := 0, 0
			registry, err := tools.NewRegistry([]tools.Registration{{
				Definition: tools.Definition{Key: "test.finish", Name: "finish", Terminal: true, InputSchema: json.RawMessage(`{"type":"object"}`)},
				Handler: tools.HandlerFunc(func(_ context.Context, q tools.ExecutionRequest) (tools.ExecutionResult, error) {
					toolCalls++
					return tools.ExecutionResult{Content: json.RawMessage(`{"answer":42}`), Receipt: tools.Receipt{ExecutionID: q.Call.ID, Disposition: "committed"}}, nil
				}),
			}})
			if err != nil {
				t.Fatal(err)
			}
			newRunner := func(store kernel.Store) (*kernel.Runtime, *agent.Runner) {
				rt, err := kernel.New(kernel.Dependencies{Store: store})
				if err != nil {
					t.Fatal(err)
				}
				r, err := agent.NewRunner(agent.Dependencies{Runtime: rt, Catalog: registry, Executor: registry, Model: nativeModel(func(context.Context, model.Request) (model.Response, error) {
					modelCalls++
					return model.Response{ToolCalls: []tools.Call{{ID: "finish-call", ToolKey: "test.finish", Name: "finish", Arguments: json.RawMessage(`{}`)}}}, nil
				})})
				if err != nil {
					t.Fatal(err)
				}
				return rt, r
			}
			request := nativeRequest("tool-interrupted")
			request.ToolKeys = []string{"test.finish"}
			_, r := newRunner(fault)
			_, startErr := r.StartRun(ctx, request)
			if !fault.fired || startErr == nil || toolCalls != 0 {
				t.Fatalf("fired=%t calls=%d error=%v", fault.fired, toolCalls, startErr)
			}
			store = reopen()
			rt, r := newRunner(store)
			current, err := rt.Load(t.Context(), request.ID)
			if err != nil {
				t.Fatal(err)
			}
			effect, err := store.LoadEffect(t.Context(), budget.ToolReservationID(request.ID, "finish-call"))
			if err != nil {
				t.Fatal(err)
			}
			done, err := r.Resume(t.Context(), request.ID, current.Run.Revision)
			if lostACK {
				if effect.Phase != kernel.EffectPending || err == nil || toolCalls != 0 || modelCalls != 1 {
					t.Fatalf("uncertain admission changed: effect=%+v calls=%d models=%d err=%v", effect, toolCalls, modelCalls, err)
				}
				return
			}
			if effect.Phase != kernel.EffectConsumed || string(effect.Outcome) != `{"disposition":"not_sent"}` {
				t.Fatalf("original no-send fact not closed: %+v", effect)
			}
			if err != nil || done.Run.Status != kernel.RunStatusCompleted || toolCalls != 1 || modelCalls != 1 {
				t.Fatalf("requeue=%+v calls=%d models=%d err=%v", done.Run, toolCalls, modelCalls, err)
			}
		})
	}
}

func runOriginalToolRecovery(t *testing.T, factory nativeEffectStoreFactory) {
	store, reopen := factory(t)
	cut := &nativeCommitFault{Store: store, kind: "tool", phase: kernel.EffectRecorded}
	request := nativeRequest("original-tool")
	request.ToolKeys = []string{"recoverable"}
	const callID = "original-call"
	const arguments = `{ "query": "<original>" }`
	const content = `{ "result": "<settled>" }`
	original := tools.ExecutionResult{Content: json.RawMessage(content),
		Receipt: tools.Receipt{ExecutionID: callID, Disposition: "committed"}}
	toolCalls, modelCalls, lookups := 0, 0, 0
	registry, err := tools.NewRegistry([]tools.Registration{{
		Definition: tools.Definition{Key: "recoverable", Name: "recoverable", Terminal: true, InputSchema: json.RawMessage(`{"type":"object"}`)},
		Handler: tools.HandlerFunc(func(_ context.Context, q tools.ExecutionRequest) (tools.ExecutionResult, error) {
			toolCalls++
			if q.RunID != request.ID || q.Call.ID != callID || string(q.Call.Arguments) != arguments {
				t.Fatalf("tool saw wrong original operation: %+v", q)
			}
			return tools.CloneExecutionResult(original), nil
		}),
	}})
	if err != nil {
		t.Fatal(err)
	}
	client := nativeModel(func(context.Context, model.Request) (model.Response, error) {
		modelCalls++
		return model.Response{ToolCalls: []tools.Call{{ID: callID, ToolKey: "recoverable", Arguments: json.RawMessage(arguments)}}}, nil
	})
	newLoop := func(s kernel.Store, verifier agent.ToolOutcomeVerifier) (*kernel.Runtime, *agent.Runner) {
		t.Helper()
		rt, err := kernel.New(kernel.Dependencies{Store: s})
		if err != nil {
			t.Fatal(err)
		}
		loop, err := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: client, Catalog: registry, Executor: registry, ToolOutcomeVerifier: verifier})
		if err != nil {
			t.Fatal(err)
		}
		return rt, loop
	}
	_, loop := newLoop(cut, nil)
	if _, err := loop.StartRun(t.Context(), request); err == nil || !cut.fired || toolCalls != 1 || modelCalls != 1 {
		t.Fatalf("receipt fault missed Tool return: fired=%v tool=%d model=%d err=%v", cut.fired, toolCalls, modelCalls, err)
	}
	store = reopen()
	verified := tools.CloneExecutionResult(original)
	verifier := agent.ToolOutcomeVerifierFunc(func(_ context.Context, q tools.ExecutionRequest) (tools.ExecutionResult, error) {
		lookups++
		if q.RunID != request.ID || q.Call.ID != callID || string(q.Call.Arguments) != arguments {
			t.Fatalf("lookup changed original operation: %+v", q)
		}
		return tools.CloneExecutionResult(verified), nil
	})
	rt, loop := newLoop(store, verifier)
	wait, err := rt.Load(t.Context(), request.ID)
	if err != nil {
		t.Fatal(err)
	}
	fact, err := store.LoadEffect(t.Context(), wait.Run.Frontier)
	if err != nil || fact.Phase != kernel.EffectPending || len(fact.Outcome) != 0 {
		t.Fatalf("unknown receipt was fabricated: %+v %v", fact, err)
	}
	if _, err := rt.Cancel(t.Context(), wait.Run.ID, wait.Run.Revision, "stop"); !errors.Is(err, kernel.ErrEffectPending) {
		t.Fatalf("cancel crossed unknown Tool effect: %v", err)
	}
	if _, err := loop.ReconcileToolOutcome(t.Context(), wait.Run.ID, wait.Run.Revision, "foreign-call"); !errors.Is(err, agent.ErrToolReceiptMismatch) || lookups != 0 {
		t.Fatalf("foreign call entered verifier: lookups=%d err=%v", lookups, err)
	}
	verified.Receipt.ExecutionID = "foreign-receipt"
	if _, err := loop.ReconcileToolOutcome(t.Context(), wait.Run.ID, wait.Run.Revision, callID); !errors.Is(err, agent.ErrToolReceiptMismatch) || lookups != 1 {
		t.Fatalf("foreign receipt accepted: lookups=%d err=%v", lookups, err)
	}
	verified = tools.CloneExecutionResult(original)
	recovered, err := loop.ReconcileToolOutcome(t.Context(), wait.Run.ID, wait.Run.Revision, callID)
	if err != nil || lookups != 2 {
		t.Fatalf("original receipt not recovered: lookups=%d err=%v", lookups, err)
	}
	store = reopen()
	fact, err = store.LoadEffect(t.Context(), fact.ID)
	if err != nil || fact.Phase != kernel.EffectRecorded {
		t.Fatalf("lost recorded Tool fact: %+v %v", fact, err)
	}
	_, loop = newLoop(store, nil)
	done, err := loop.Resume(t.Context(), recovered.Run.ID, recovered.Run.Revision)
	if err != nil || done.Run.Status != kernel.RunStatusCompleted || toolCalls != 1 || modelCalls != 1 || lookups != 2 {
		t.Fatalf("recorded receipt replayed or lost: %+v tool=%d model=%d lookups=%d err=%v", done.Run, toolCalls, modelCalls, lookups, err)
	}
	consumed, err := store.LoadEffect(t.Context(), fact.ID)
	if err != nil || consumed.Phase != kernel.EffectConsumed || string(consumed.Outcome) != string(fact.Outcome) {
		t.Fatalf("consumption changed original evidence: %+v %v", consumed, err)
	}
}

func runNativeExternalInputRetainsUnknownUntilOriginalEvidence(t *testing.T, factory nativeEffectStoreFactory) {
	const marker = ` { "\u0064isposition" : "not_\u0073ent" } `
	t.Run("unknown-dispatch", func(t *testing.T) {
		runNativeExternalInput(t, factory, marker, nil, errors.New("original response unavailable"))
	})
	t.Run("reserved-outcome", func(t *testing.T) {
		runNativeExternalInput(t, factory, marker, json.RawMessage(marker), nil)
	})
}

func runNativeExternalInput(t *testing.T, factory nativeEffectStoreFactory, marker string, outcome json.RawMessage, applyErr error) {
	const responseID = "original"
	const inputJSON = ` { "selected": "<confirmed>", "literal": "\u003cunchanged>" } `
	const receiptJSON = ` { "disposition": "not_sent", "confirmation": "<original_adapter>" } `
	ctx := t.Context()
	base, reopen := factory(t)
	newRunner := func(store kernel.Store) (*kernel.Runtime, *agent.Runner) {
		rt, err := kernel.New(kernel.Dependencies{Store: store})
		if err != nil {
			t.Fatal(err)
		}
		runner, err := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: nativeModel(func(context.Context, model.Request) (model.Response, error) {
			t.Error("unknown external input advanced Agent loop")
			return model.Response{}, errors.New("unexpected model dispatch")
		})})
		if err != nil {
			t.Fatal(err)
		}
		return rt, runner
	}
	_, runner := newRunner(base)
	source, err := runner.PrepareRun(ctx, nativeRequest("external-input"))
	if err != nil {
		t.Fatal(err)
	}
	runID := source.Run.ID
	input := json.RawMessage(inputJSON)
	first, err := runner.LoadExternalInput(ctx, runID, responseID, input)
	if !errors.Is(err, kernel.ErrNotFound) || first.ID == "" {
		t.Fatalf("initial external input lookup: %+v err=%v", first, err)
	}
	noSendErr := errors.New("adapter certified no request was sent")
	noSendCalls := 0
	unsent, settled, err := runner.ResolveExternalInput(ctx, runID, responseID, input, func(context.Context) (json.RawMessage, bool, error) {
		noSendCalls++
		return nil, true, noSendErr
	})
	if !errors.Is(err, noSendErr) || settled || noSendCalls != 1 || unsent.Run.Frontier != "" {
		t.Fatalf("certified no-send: frontier=%q settled=%t calls=%d err=%v", unsent.Run.Frontier, settled, noSendCalls, err)
	}
	input[0] = '['
	input = json.RawMessage(inputJSON)
	closed, err := base.LoadEffect(ctx, first.ID)
	if err != nil || closed.Phase != kernel.EffectConsumed || string(closed.Input) != inputJSON || string(closed.Outcome) != `{"disposition":"not_sent"}` {
		t.Fatalf("missing immutable no-send fact: %+v err=%v", closed, err)
	}
	attempt, err := runner.LoadExternalInput(ctx, runID, responseID, input)
	if !errors.Is(err, kernel.ErrNotFound) || attempt.ID == "" || attempt.ID == first.ID {
		t.Fatalf("certified no-send did not enable a fresh attempt: %+v err=%v", attempt, err)
	}

	calls := 0
	apply := func(context.Context) (json.RawMessage, bool, error) {
		calls++
		return outcome, false, applyErr
	}
	_, settled, err = runner.ResolveExternalInput(ctx, runID, responseID, input, apply)
	if !errors.Is(err, kernel.ErrEffectPending) || settled || calls != 1 {
		t.Fatalf("unsettled response: settled=%t calls=%d err=%v", settled, calls, err)
	}
	base = reopen()
	rt, runner := newRunner(base)
	observed, err := rt.Load(ctx, runID)
	if err != nil || observed.Run.Frontier != attempt.ID {
		t.Fatalf("second attempt did not survive reopen: %+v err=%v", observed.Run, err)
	}
	if _, err = runner.Resume(ctx, observed.Run.ID, observed.Run.Revision); !errors.Is(err, kernel.ErrEffectPending) {
		t.Fatalf("Resume crossed unresolved external work: %v", err)
	}
	if _, err = rt.Cancel(ctx, observed.Run.ID, observed.Run.Revision, "stop"); !errors.Is(err, kernel.ErrEffectPending) {
		t.Fatalf("Cancel erased unresolved external work: %v", err)
	}
	if _, _, err = runner.ResolveExternalInput(ctx, runID, responseID, input, apply); !errors.Is(err, kernel.ErrEffectPending) || calls != 1 {
		t.Fatalf("resubmission dispatched again: calls=%d err=%v", calls, err)
	}
	unchanged, settled, err := runner.ReconcileExternalInput(ctx, runID, responseID, input,
		func(context.Context) (json.RawMessage, error) { return json.RawMessage(marker), nil })
	if !errors.Is(err, kernel.ErrEffectPending) || settled || unchanged.Run.Revision != observed.Run.Revision {
		t.Fatalf("reserved verifier outcome settled the attempt: %+v settled=%t err=%v", unchanged.Run, settled, err)
	}
	receipt := json.RawMessage(receiptJSON)
	cut := &nativeCommitFault{Store: base, kind: "interaction", phase: kernel.EffectConsumed, after: true}
	_, runner = newRunner(cut)
	resolved, settled, err := runner.ReconcileExternalInput(ctx, runID, responseID, input,
		func(context.Context) (json.RawMessage, error) { return receipt, nil })
	if err != nil || !settled || !cut.fired {
		t.Fatalf("original reconciliation at lost ACK: %+v settled=%t fired=%t err=%v", resolved.Run, settled, cut.fired, err)
	}
	receipt[0] = '['
	base = reopen()
	rt, runner = newRunner(base)
	fact, err := base.LoadEffect(ctx, observed.Run.Frontier)
	if err != nil || fact.Phase != kernel.EffectConsumed || string(fact.Input) != inputJSON || string(fact.Outcome) != receiptJSON {
		t.Fatalf("authoritative original result did not persist unchanged: %+v err=%v", fact, err)
	}
	fact.Input[0], fact.Outcome[0] = '[', '['
	again, settled, err := runner.ResolveExternalInput(ctx, runID, responseID, input, apply)
	if err != nil || settled || calls != 1 || again.Run.Revision != resolved.Run.Revision {
		t.Fatalf("committed retry changed state or dispatched: %+v settled=%t calls=%d err=%v", again.Run, settled, calls, err)
	}
	fact, err = base.LoadEffect(ctx, observed.Run.Frontier)
	if err != nil || string(fact.Input) != inputJSON || string(fact.Outcome) != receiptJSON {
		t.Fatalf("reading an effect exposed mutable evidence: %+v err=%v", fact, err)
	}
	cancelled, err := rt.Cancel(ctx, resolved.Run.ID, resolved.Run.Revision, "stop")
	if err != nil || cancelled.Run.Status != kernel.RunStatusCancelled {
		t.Fatalf("stop after settlement: %+v %v", cancelled.Run, err)
	}
}

func runNativeEffectCommitBoundaries(t *testing.T, factory nativeEffectStoreFactory) {
	for _, tc := range []struct {
		name      string
		phase     kernel.EffectPhase
		after     bool
		calls     int
		completed bool
	}{
		{"admit-before", kernel.EffectPending, false, 0, false},
		{"admit-ack-lost", kernel.EffectPending, true, 0, false},
		{"record-before", kernel.EffectRecorded, false, 1, false},
		{"record-ack-lost", kernel.EffectRecorded, true, 1, true},
		{"consume-ack-lost", kernel.EffectConsumed, true, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, reopen := factory(t)
			cut := &nativeCommitFault{Store: base, phase: tc.phase, after: tc.after}
			rt, e := kernel.New(kernel.Dependencies{Store: cut})
			if e != nil {
				t.Fatal(e)
			}
			calls := 0
			r, e := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: nativeModel(func(context.Context, model.Request) (model.Response, error) {
				calls++
				return model.Response{Content: "original completed response", ResponseID: "original"}, nil
			})})
			if e != nil {
				t.Fatal(e)
			}
			_, startErr := r.StartRun(t.Context(), nativeRequest("faulted"))
			if !cut.fired || calls != tc.calls || (startErr == nil) != tc.completed {
				t.Fatalf("fired=%v calls=%d error=%v", cut.fired, calls, startErr)
			}
			base = reopen()
			fresh, e := kernel.New(kernel.Dependencies{Store: base})
			if e != nil {
				t.Fatal(e)
			}
			current, e := fresh.Load(t.Context(), "faulted")
			if e != nil {
				t.Fatal(e)
			}
			if tc.completed {
				if current.Run.Status != kernel.RunStatusCompleted {
					t.Fatalf("lost committed completion: %+v", current.Run)
				}
				return
			}
			if current.Run.Status != kernel.RunStatusRunning {
				t.Fatalf("invented terminal outcome: %+v", current.Run)
			}
			if tc.name == "admit-before" {
				if current.Run.Frontier != "" {
					t.Fatal("pre-write failure left physical effect")
				}
				return
			}
			if _, e = fresh.Cancel(t.Context(), current.Run.ID, current.Run.Revision, "stop"); !errors.Is(e, kernel.ErrEffectPending) {
				t.Fatalf("pending effect falsely settled: %v", e)
			}
			observer, e := agent.NewRunner(agent.Dependencies{Runtime: fresh, Model: nativeModel(func(context.Context, model.Request) (model.Response, error) {
				t.Error("pending effect replayed")
				return model.Response{}, errors.New("forbidden")
			})})
			if e != nil {
				t.Fatal(e)
			}
			if _, e = observer.Resume(t.Context(), current.Run.ID, current.Run.Revision); !errors.Is(e, agent.ErrModelOutcomeUnknown) {
				t.Fatalf("unknown admission/return promoted: %v", e)
			}
		})
	}
}

func runNativeEffectCancellationRaceAndChildren(t *testing.T, factory nativeEffectStoreFactory) {
	store, _ := factory(t)
	rt, e := kernel.New(kernel.Dependencies{Store: store})
	if e != nil {
		t.Fatal(e)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	result := make(chan error, 1)
	r, e := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: nativeModel(func(context.Context, model.Request) (model.Response, error) {
		close(entered)
		<-release
		return model.Response{Content: "original"}, nil
	})})
	if e != nil {
		t.Fatal(e)
	}
	go func() { _, e := r.StartRun(t.Context(), nativeRequest("racing")); result <- e }()
	<-entered
	current, e := rt.Load(t.Context(), "racing")
	if e != nil {
		t.Fatal(e)
	}
	_, cancelErr := rt.Cancel(t.Context(), current.Run.ID, current.Run.Revision, "concurrent")
	close(release)
	callErr := <-result
	if !errors.Is(cancelErr, kernel.ErrEffectPending) || callErr != nil {
		t.Fatalf("cancel=%v original return=%v", cancelErr, callErr)
	}
	parent, e := r.PrepareRun(t.Context(), nativeRequest("parent"))
	if e != nil {
		t.Fatal(e)
	}
	q := nativeRequest("child")
	q.LogicalParentRunID = parent.Run.ID
	q.OriginFingerprint = agent.FrozenOriginFingerprint([]byte("original child selection"))
	child, e := r.PrepareRun(t.Context(), q)
	if e != nil {
		t.Fatal(e)
	}
	cancelled, e := rt.Cancel(t.Context(), parent.Run.ID, parent.Run.Revision, "whole subtree")
	if e != nil || cancelled.Run.Status != kernel.RunStatusCancelled {
		t.Fatalf("parent cancel=%+v %v", cancelled.Run, e)
	}
	child, e = rt.Load(t.Context(), child.Run.ID)
	if e != nil || child.Run.Status != kernel.RunStatusCancelled {
		t.Fatalf("child cancel=%+v %v", child.Run, e)
	}
	remoteParent, e := r.PrepareRun(t.Context(), nativeRequest("remote-parent"))
	if e != nil {
		t.Fatal(e)
	}
	remote, e := rt.Create(t.Context(), kernel.CreateRequest{ID: "original-remote", Kind: "agent.remote", LogicalParentRunID: remoteParent.Run.ID, Actor: remoteParent.Run.Actor, Thread: remoteParent.Run.Thread, Goal: "external original operation", State: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = rt.Cancel(t.Context(), remoteParent.Run.ID, remoteParent.Run.Revision, "not a remote ACK"); !errors.Is(e, kernel.ErrEffectPending) {
		t.Fatalf("generic subtree invented protocol receipt: %v", e)
	}
	remote, e = rt.Load(t.Context(), remote.Run.ID)
	if e != nil || remote.Run.Status != kernel.RunStatusRunning {
		t.Fatalf("remote falsely terminal: %+v %v", remote.Run, e)
	}
}

func nativeRequest(id string) agent.StartRequest {
	return agent.StartRequest{MaxModelOutputTokens: 128, ID: id, Actor: kernel.ActorRef{TenantID: "tenant", ActorID: "actor"}, Thread: kernel.ThreadRef{Kind: "test", ID: "thread"}, Goal: "native operation"}
}

func runChildOrigin(t *testing.T, factory nativeEffectStoreFactory) {
	store, reopen := factory(t)
	modelCalls := 0
	newLoop := func(s kernel.Store) (*kernel.Runtime, *agent.Runner) {
		t.Helper()
		rt, err := kernel.New(kernel.Dependencies{Store: s})
		if err != nil {
			t.Fatal(err)
		}
		loop, err := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: nativeModel(func(context.Context, model.Request) (model.Response, error) {
			modelCalls++
			return model.Response{Content: "from child"}, nil
		})})
		if err != nil {
			t.Fatal(err)
		}
		return rt, loop
	}
	rt, loop := newLoop(store)
	parent, err := loop.PrepareRun(t.Context(), nativeRequest("live-parent"))
	if err != nil {
		t.Fatal(err)
	}
	q := nativeRequest("child")
	q.LogicalParentRunID = parent.Run.ID
	origin := []byte("frozen child selection")
	q.OriginFingerprint = agent.FrozenOriginFingerprint(origin)
	for _, tc := range []struct {
		name string
		edit func(*agent.StartRequest)
	}{
		{"foreign-tenant", func(q *agent.StartRequest) { q.Actor.TenantID = "foreign" }},
		{"foreign-actor", func(q *agent.StartRequest) { q.Actor.ActorID = "foreign" }},
		{"foreign-thread", func(q *agent.StartRequest) { q.Thread.ID = "foreign" }},
		{"missing-parent", func(q *agent.StartRequest) { q.LogicalParentRunID = "absent" }},
		{"missing-origin", func(q *agent.StartRequest) { q.OriginFingerprint = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			invalid := q
			invalid.ID = tc.name
			tc.edit(&invalid)
			if _, err := loop.StartRun(t.Context(), invalid); err == nil || modelCalls != 0 {
				t.Fatalf("invalid child dispatched: calls=%d err=%v", modelCalls, err)
			}
			if _, err := rt.Load(t.Context(), invalid.ID); !errors.Is(err, kernel.ErrNotFound) {
				t.Fatalf("invalid child persisted: %v", err)
			}
		})
	}
	child, err := loop.PrepareRun(t.Context(), q)
	if err != nil || child.Run.LogicalParentRunID != parent.Run.ID || !agent.MatchesFrozenOrigin(child, origin) {
		t.Fatalf("child lost original selection: %+v %v", child.Run, err)
	}
	rt, loop = newLoop(reopen())
	for _, rev := range []uint64{0, child.Run.Revision + 1} {
		if _, err := loop.Resume(t.Context(), child.Run.ID, rev); !errors.Is(err, kernel.ErrConflict) || modelCalls != 0 {
			t.Fatalf("wrong revision %d dispatched child: calls=%d err=%v", rev, modelCalls, err)
		}
	}
	done, err := loop.Resume(t.Context(), child.Run.ID, child.Run.Revision)
	if err != nil || done.Run.Status != kernel.RunStatusCompleted || modelCalls != 1 {
		t.Fatalf("original child did not complete: %+v calls=%d err=%v", done.Run, modelCalls, err)
	}
	if _, err := loop.StartRun(t.Context(), q); err == nil || modelCalls != 1 {
		t.Fatalf("duplicate child dispatched again: calls=%d err=%v", modelCalls, err)
	}
	current, err := rt.Load(t.Context(), parent.Run.ID)
	if err != nil || current.Run.Revision != parent.Run.Revision {
		t.Fatalf("child advanced its parent: %+v %v", current.Run, err)
	}
	if _, err = rt.Cancel(t.Context(), current.Run.ID, current.Run.Revision, "stop"); err != nil {
		t.Fatal(err)
	}
	q.ID = "late-child"
	if _, err = loop.StartRun(t.Context(), q); !errors.Is(err, kernel.ErrExecutionConflict) || modelCalls != 1 {
		t.Fatalf("terminal parent allowed dispatch: calls=%d err=%v", modelCalls, err)
	}
	if _, err = rt.Load(t.Context(), q.ID); !errors.Is(err, kernel.ErrNotFound) {
		t.Fatalf("late child persisted: %v", err)
	}
}

func runNativeApproval(t *testing.T, factory nativeEffectStoreFactory) {
	for _, tc := range []struct {
		name     string
		child    bool
		decision plugin.ApprovalDecision
	}{
		{"root-approval", false, plugin.ApprovalApprove},
		{"child-approval", true, plugin.ApprovalApprove},
		{"rejection", false, plugin.ApprovalReject},
		{"parent-cancel", true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, reopen := factory(t)
			request := nativeRequest("approved-run")
			request.ToolKeys = []string{"approved-action"}
			modelCalls, toolCalls, checks := 0, 0, 0
			const original = `{ "exact": "<original>" }`
			registry, err := tools.NewRegistry([]tools.Registration{{
				Definition: tools.Definition{Key: "approved-action", Name: "approve", Terminal: true, InputSchema: json.RawMessage(`{"type":"object"}`)},
				Handler: tools.HandlerFunc(func(_ context.Context, q tools.ExecutionRequest) (tools.ExecutionResult, error) {
					toolCalls++
					if q.Call.ID != "exact-call" || string(q.Call.Arguments) != original {
						t.Fatalf("approval was rebound: %+v", q.Call)
					}
					return tools.ExecutionResult{Content: json.RawMessage(`{"done":true}`), Receipt: tools.Receipt{ExecutionID: q.Call.ID, Disposition: "committed"}}, nil
				}),
			}})
			if err != nil {
				t.Fatal(err)
			}
			policy, err := agent.NewBoundedToolApproval(func(_ context.Context, q tools.ExecutionRequest) (plugin.ApprovalRequirement, error) {
				checks++
				if q.Call.ID != "exact-call" || string(q.Call.Arguments) != original {
					t.Fatalf("approval policy saw the wrong call: %+v", q.Call)
				}
				return plugin.ApprovalRequired, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			newLoop := func(s kernel.Store) (*kernel.Runtime, *agent.Runner) {
				t.Helper()
				rt, err := kernel.New(kernel.Dependencies{Store: s})
				if err != nil {
					t.Fatal(err)
				}
				interactions, err := interaction.New(rt)
				if err != nil {
					t.Fatal(err)
				}
				r, err := agent.NewRunner(agent.Dependencies{Runtime: rt, Catalog: registry, Executor: registry,
					Approvals: interactionadapter.New(interactions), ApprovalPolicies: []plugin.ApprovalPolicy{policy}, DeferResumption: true,
					Model: nativeModel(func(context.Context, model.Request) (model.Response, error) {
						modelCalls++
						if modelCalls == 1 {
							return model.Response{ToolCalls: []tools.Call{{ID: "exact-call", ToolKey: "approved-action", Arguments: json.RawMessage(original)}}}, nil
						}
						return model.Response{Content: "No external action taken"}, nil
					}),
				})
				if err != nil {
					t.Fatal(err)
				}
				return rt, r
			}
			_, runner := newLoop(store)
			var parent kernel.Snapshot
			if tc.child {
				parent, err = runner.PrepareRun(t.Context(), nativeRequest("approval-parent"))
				if err != nil {
					t.Fatal(err)
				}
				request.LogicalParentRunID = parent.Run.ID
				request.OriginFingerprint = agent.FrozenOriginFingerprint([]byte("child approval"))
			}
			wait, err := runner.StartRun(t.Context(), request)
			if err != nil || wait.Run.Status != kernel.RunStatusWaitingInput || checks != 1 || modelCalls != 1 || toolCalls != 0 {
				t.Fatalf("approval wait: %+v checks=%d model=%d tool=%d err=%v", wait.Run, checks, modelCalls, toolCalls, err)
			}
			effectID := budget.ToolReservationID(request.ID, "exact-call")
			if _, err := store.LoadEffect(t.Context(), effectID); !errors.Is(err, kernel.ErrNotFound) {
				t.Fatalf("tool admitted before approval: %v", err)
			}
			store = reopen()
			rt, runner := newLoop(store)
			if _, err := runner.Resume(t.Context(), wait.Run.ID, wait.Run.Revision); !errors.Is(err, agent.ErrApprovalRequired) {
				t.Fatalf("Resume skipped approval: %v", err)
			}
			approval := plugin.ApprovalResponse{Decision: tc.decision}
			if tc.decision == "" {
				cancelled, err := rt.Cancel(t.Context(), parent.Run.ID, parent.Run.Revision, "cancel the child")
				if err != nil || cancelled.Run.Status != kernel.RunStatusCancelled {
					t.Fatalf("cancel parent: %+v %v", cancelled.Run, err)
				}
				cancelled, err = rt.Load(t.Context(), wait.Run.ID)
				if err != nil || cancelled.Run.Status != kernel.RunStatusCancelled {
					t.Fatalf("cancel child: %+v %v", cancelled.Run, err)
				}
				approval.Decision = plugin.ApprovalApprove
				if _, err = runner.ResolveApproval(t.Context(), cancelled.Run.ID, cancelled.Run.Revision, approval); err == nil || toolCalls != 0 {
					t.Fatalf("terminal child took approval: calls=%d err=%v", toolCalls, err)
				}
				return
			}
			if _, err := runner.ResolveApproval(t.Context(), wait.Run.ID, wait.Run.Revision+1, approval); !errors.Is(err, kernel.ErrConflict) {
				t.Fatalf("stale decision accepted: %v", err)
			}
			running, err := runner.ResolveApproval(t.Context(), wait.Run.ID, wait.Run.Revision, approval)
			if err != nil || running.Run.Status != kernel.RunStatusRunning || toolCalls != 0 {
				t.Fatalf("resolve: %+v calls=%d err=%v", running.Run, toolCalls, err)
			}
			if _, err = runner.ResolveApproval(t.Context(), wait.Run.ID, wait.Run.Revision, approval); !errors.Is(err, kernel.ErrConflict) || toolCalls != 0 {
				t.Fatalf("repeated decision changed outcome: calls=%d err=%v", toolCalls, err)
			}
			store = reopen()
			_, runner = newLoop(store)
			finished, err := runner.Resume(t.Context(), running.Run.ID, running.Run.Revision)
			if err != nil || finished.Run.Status != kernel.RunStatusCompleted || checks != 1 {
				t.Fatalf("resume after reopen: %+v checks=%d err=%v", finished.Run, checks, err)
			}
			fact, err := store.LoadEffect(t.Context(), effectID)
			if tc.decision == plugin.ApprovalReject {
				if !errors.Is(err, kernel.ErrNotFound) || toolCalls != 0 {
					t.Fatalf("rejected tool ran: calls=%d fact=%+v err=%v", toolCalls, fact, err)
				}
			} else if err != nil || toolCalls != 1 || fact.Phase != kernel.EffectConsumed {
				t.Fatalf("lost original tool outcome: calls=%d fact=%+v err=%v", toolCalls, fact, err)
			}
		})
	}
}

func runNativeEffectCutover(t *testing.T, factory nativeEffectStoreFactory) {
	store, reopen := factory(t)
	rt, e := kernel.New(kernel.Dependencies{Store: store})
	if e != nil {
		t.Fatal(e)
	}
	calls := 0
	r, e := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: nativeModel(func(context.Context, model.Request) (model.Response, error) {
		calls++
		return model.Response{Content: "done"}, nil
	})})
	if e != nil {
		t.Fatal(e)
	}
	done, e := r.StartRun(t.Context(), nativeRequest("native-complete"))
	if e != nil {
		t.Fatal(e)
	}
	if done.Run.Status != kernel.RunStatusCompleted || done.Run.Frontier != "" || calls != 1 {
		t.Fatalf("completion=%+v calls=%d", done.Run, calls)
	}
	view, e := agent.ViewState(done)
	if e != nil || len(view.ModelInvocations) != 1 {
		t.Fatalf("view=%+v err=%v", view, e)
	}
	effect, e := store.LoadEffect(t.Context(), view.ModelInvocations[0].ID)
	if e != nil || effect.Phase != kernel.EffectConsumed || !json.Valid(effect.Outcome) {
		t.Fatalf("effect=%+v err=%v", effect, e)
	}
	unknownCalls := 0
	unknown, e := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: nativeModel(func(context.Context, model.Request) (model.Response, error) {
		unknownCalls++
		return model.Response{}, errors.New("connection lost after provider admission")
	})})
	if e != nil {
		t.Fatal(e)
	}
	pending, startErr := unknown.StartRun(t.Context(), nativeRequest("native-unknown"))
	if startErr == nil || pending.Run.ID == "" {
		t.Fatalf("pending=%+v err=%v", pending.Run, startErr)
	}
	if _, e = unknown.Resume(t.Context(), pending.Run.ID, pending.Run.Revision); !errors.Is(e, agent.ErrModelOutcomeUnknown) {
		t.Fatalf("unknown resumed: %v", e)
	}
	current, _ := rt.Load(t.Context(), pending.Run.ID)
	if _, e = rt.Cancel(t.Context(), current.Run.ID, current.Run.Revision, "cancel"); !errors.Is(e, kernel.ErrEffectPending) {
		t.Fatalf("unknown falsely cancelled: %v", e)
	}
	if unknownCalls != 1 {
		t.Fatalf("unknown effect reissued %d times", unknownCalls)
	}
	lease, e := rt.AcquireExecution(t.Context(), kernel.ExecutionAcquireRequest{RunID: current.Run.ID, OwnerID: "foreign-computation", LeaseDuration: time.Minute})
	if e != nil {
		t.Fatal(e)
	}
	bound, e := rt.WithExecution(lease)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = bound.Apply(t.Context(), current.Run.ID, current.Run.Revision, kernel.Mutation{Status: current.Run.Status, State: current.State, Checkpoint: current.Checkpoint}); !errors.Is(e, kernel.ErrExecutionRequired) {
		t.Fatalf("lease alone rewrote native frontier: %v", e)
	}
	original, e := store.LoadEffect(t.Context(), current.Run.Frontier)
	if e != nil {
		t.Fatal(e)
	}
	forged := original
	forged.Phase = kernel.EffectConsumed
	forged.Outcome = json.RawMessage(`{"notAnOriginalReceipt":true}`)
	nextRun := current.Run
	nextRun.Revision++
	if _, _, e = store.Commit(t.Context(), current.Run.ID, current.Run.Revision, kernel.StoreMutation{Record: kernel.Record{Run: nextRun, State: current.State, Checkpoint: current.Checkpoint}, Effects: []kernel.EffectChange{{Before: &original, After: forged}}}, kernel.LeaseCommit(lease)); !errors.Is(e, kernel.ErrExecutionRequired) {
		t.Fatalf("lease forged original receipt: %v", e)
	}
	if e = rt.ReleaseExecution(t.Context(), lease); e != nil {
		t.Fatal(e)
	}
	store = reopen()
	rt, e = kernel.New(kernel.Dependencies{Store: store})
	if e != nil {
		t.Fatal(e)
	}
	recoverer, e := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: nativeModel(func(context.Context, model.Request) (model.Response, error) {
		t.Error("recovery redispatched model")
		return model.Response{}, errors.New("forbidden")
	}), ModelOutcomeVerifier: agent.ModelOutcomeVerifierFunc(func(_ context.Context, q model.Request) (model.Response, error) {
		if q.RunID != pending.Run.ID || q.InvocationID == "" {
			return model.Response{}, errors.New("wrong original request")
		}
		return model.Response{Content: "original recovered result", ResponseID: "original-receipt"}, nil
	})})
	if e != nil {
		t.Fatal(e)
	}
	repaired, e := recoverer.ReconcileModelOutcome(t.Context(), current.Run.ID, current.Run.Revision)
	if e != nil {
		t.Fatal(e)
	}
	completed, e := recoverer.Resume(t.Context(), repaired.Run.ID, repaired.Run.Revision)
	if e != nil || completed.Run.Status != kernel.RunStatusCompleted {
		t.Fatalf("recovery=%+v err=%v", completed.Run, e)
	}
	toolCalls := 0
	const rawArguments = `{ "tag" : "<original>" }`
	const rawToolResult = `{ "answer": 42 }`
	registry, e := tools.NewRegistry([]tools.Registration{{Definition: tools.Definition{Key: "test.finish", Name: "finish", InputSchema: json.RawMessage(`{"type":"object"}`), Terminal: true}, Handler: tools.HandlerFunc(func(_ context.Context, q tools.ExecutionRequest) (tools.ExecutionResult, error) {
		toolCalls++
		if string(q.Call.Arguments) != rawArguments {
			t.Fatalf("changed original Tool args: %s", q.Call.Arguments)
		}
		return tools.ExecutionResult{Content: json.RawMessage(rawToolResult), Receipt: tools.Receipt{ExecutionID: q.Call.ID, Disposition: "committed"}}, nil
	})}})
	if e != nil {
		t.Fatal(e)
	}
	toolRunner, e := agent.NewRunner(agent.Dependencies{Runtime: rt, Catalog: registry, Executor: registry, Model: nativeModel(func(context.Context, model.Request) (model.Response, error) {
		return model.Response{ToolCalls: []tools.Call{{ID: "finish-call", ToolKey: "test.finish", Name: "finish", Arguments: json.RawMessage(rawArguments)}}}, nil
	})})
	if e != nil {
		t.Fatal(e)
	}
	request := nativeRequest("native-tool")
	request.ToolKeys = []string{"test.finish"}
	toolDone, e := toolRunner.StartRun(t.Context(), request)
	if e != nil || toolDone.Run.Status != kernel.RunStatusCompleted || toolCalls != 1 {
		t.Fatalf("tool=%+v calls=%d err=%v", toolDone.Run, toolCalls, e)
	}
	store = reopen()
	toolEffect, e := store.LoadEffect(t.Context(), budget.ToolReservationID("native-tool", "finish-call"))
	if e != nil || toolEffect.Phase != kernel.EffectConsumed {
		t.Fatalf("tool effect=%+v err=%v", toolEffect, e)
	}
	var originalTool struct {
		Result   tools.ExecutionResult
		Evidence jsoncontract.OpaqueEvidence
	}
	if json.Unmarshal(toolEffect.Outcome, &originalTool) != nil ||
		jsoncontract.RestoreOpaque(originalTool.Evidence.Version, &originalTool.Result, &originalTool.Evidence) != nil ||
		originalTool.Result.Receipt.ExecutionID != "finish-call" || string(originalTool.Result.Content) != rawToolResult {
		t.Fatalf("lost raw original tool outcome: %s", toolEffect.Outcome)
	}
}
