package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	runtimemodel "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

type externalClock struct{ now time.Time }

func (clock *externalClock) Now() time.Time { return clock.now }

type externalModel struct{ calls int }

func (model *externalModel) Generate(context.Context, runtimemodel.Request) (runtimemodel.Response, error) {
	model.calls++
	return runtimemodel.Response{ToolCalls: []tools.Call{{ID: "external-call", ToolKey: "test.external", Arguments: json.RawMessage(`{}`)}}}, nil
}

type externalFixture struct {
	controlOwner agent.ExternalToolNoEffectVerifier

	store      *memory.Store
	runtime    *kernel.Runtime
	runner     *agent.Runner
	model      *externalModel
	registry   *tools.Registry
	clock      *externalClock
	ready      bool
	executions int
	lookups    int
}

func newExternalFixture(t *testing.T) *externalFixture {
	t.Helper()
	clock := &externalClock{now: time.Date(2026, 10, 13, 0, 0, 0, 0, time.UTC)}
	fixture := &externalFixture{store: memory.NewStoreWithExecutionClock(clock), model: &externalModel{}, clock: clock}
	fixture.registry = mustRegistry(t, []tools.Registration{{
		Definition: tools.Definition{Key: "test.external", Name: "external", InputSchema: json.RawMessage(`{"type":"object"}`), Terminal: true},
		Handler: tools.HandlerFunc(func(_ context.Context, request tools.ExecutionRequest) (tools.ExecutionResult, error) {
			fixture.executions++
			if fixture.executions > 1 {
				return tools.ExecutionResult{}, errors.New("external Tool was incorrectly reissued while waiting for receipt")
			}
			deadline := fixture.clock.Now().Add(2 * time.Minute)
			return tools.ExecutionResult{
				Content: json.RawMessage(`null`), Receipt: tools.Receipt{ExecutionID: request.Call.ID, Disposition: tools.ReceiptDispositionPending},
				Pending: &tools.PendingExecution{Kind: tools.PendingExternalResult, OperationID: "external-operation", InputDigest: strings.Repeat("a", 64), DeadlineAt: &deadline},
			}, nil
		}),
	}})
	fixture.restart(t, fixture.store)
	return fixture
}

func (fixture *externalFixture) restart(t *testing.T, store kernel.Store) {
	t.Helper()
	var err error
	fixture.runtime, err = kernel.New(kernel.Dependencies{Store: store, Clock: fixture.clock})
	if err != nil {
		t.Fatal(err)
	}
	fixture.runner, err = agent.NewRunner(agent.Dependencies{
		ExternalToolNoEffectVerifier: fixture.controlOwner,
		Runtime:                      fixture.runtime, Model: fixture.model, Catalog: fixture.registry, Executor: fixture.registry, Clock: fixture.clock,
		ToolOutcomeVerifier: agent.ToolOutcomeVerifierFunc(func(_ context.Context, request tools.ExecutionRequest) (tools.ExecutionResult, error) {
			fixture.lookups++
			if !fixture.ready || request.Call.ID != "external-call" || request.RunID != "external-run" {
				return tools.ExecutionResult{}, errors.New("external provider has no verified COMMIT")
			}
			return tools.ExecutionResult{Content: json.RawMessage(`{"answer":42}`),
				Receipt: tools.Receipt{ExecutionID: request.Call.ID, Disposition: "committed", OwnerReceiptDigest: strings.Repeat("b", 64)}}, nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (fixture *externalFixture) start(t *testing.T) kernel.Snapshot {
	t.Helper()
	snapshot, err := fixture.runner.StartRun(t.Context(), startRequest("external-run", "external-request", "compute", "test.external"))
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Run.Status != kernel.RunStatusRunning {
		t.Fatalf("status = %s", snapshot.Run.Status)
	}
	return snapshot
}

func externalSignal() agent.ExternalToolResultSignal {
	return agent.ExternalToolResultSignal{RunID: "external-run", CallID: "external-call", OperationID: "external-operation", InputDigest: strings.Repeat("a", 64), SignalID: "receipt-ready"}
}

func TestExternalWaitSixtySecondsDoesNotWriteInvokeOrConsume(t *testing.T) {
	fixture := newExternalFixture(t)
	waiting := fixture.start(t)
	wait, err := fixture.runner.QueryPendingTool(t.Context(), waiting.Run.ID, "external-call")
	if err != nil {
		t.Fatal(err)
	}
	for second := 1; second <= 60; second++ {
		fixture.clock.now = fixture.clock.now.Add(time.Second)
		next, resumeErr := fixture.runner.Resume(t.Context(), waiting.Run.ID, waiting.Run.Revision)
		if !errors.Is(resumeErr, agent.ErrToolOutcomeUnknown) || next.Run.Revision != waiting.Run.Revision || next.EventHead != waiting.EventHead {
			t.Fatalf("second %d wrote state or events: %#v, %v", second, next.Run, resumeErr)
		}
	}
	if fixture.executions != 1 || fixture.model.calls != 1 {
		t.Fatalf("executions=%d model=%d", fixture.executions, fixture.model.calls)
	}
	view, err := agent.ViewState(waiting)
	if err != nil || view.Budget.Usage.ToolCalls != 0 || view.PendingTool == nil || view.PendingTool.Ready {
		t.Fatalf("view=%#v, %v", view, err)
	}
	deadlineCopy := *wait.DeadlineAt
	*wait.DeadlineAt = time.Time{}
	again, err := fixture.runner.QueryPendingTool(t.Context(), waiting.Run.ID, "external-call")
	if err != nil || !again.DeadlineAt.Equal(deadlineCopy) {
		t.Fatalf("query mutated stored deadline: %#v, %v", again, err)
	}
}

func TestExternalSignalConcurrentDuplicateAndRestartConsumesOnce(t *testing.T) {
	fixture := newExternalFixture(t)
	fixture.start(t)
	// Simulates the host's durable receipt/outbox becoming available.
	fixture.ready = true
	var group sync.WaitGroup
	errorsChannel := make(chan error, 12)
	for range 12 {
		group.Go(func() {
			_, err := fixture.runner.NotifyExternalToolResultReady(t.Context(), externalSignal())
			errorsChannel <- err
		})
	}
	group.Wait()
	close(errorsChannel)
	for err := range errorsChannel {
		if err != nil {
			t.Fatal(err)
		}
	}
	fixture.restart(t, fixture.store)
	current, err := fixture.runtime.Load(t.Context(), "external-run")
	if err != nil {
		t.Fatal(err)
	}
	ready, err := fixture.runner.QueryPendingTool(t.Context(), current.Run.ID, "external-call")
	if err != nil || ready.SignalID != externalSignal().SignalID {
		t.Fatalf("original signal lost: %+v %v", ready, err)
	}
	completed, err := fixture.runner.ResumeToolWait(t.Context(), current.Run.ID, current.Run.Revision, ready.Generation)
	if err != nil || completed.Run.Status != kernel.RunStatusCompleted {
		t.Fatalf("completed=%#v, %v", completed.Run, err)
	}
	view, err := agent.ViewState(completed)
	if err != nil || view.Budget.Usage.ToolCalls != 1 || view.PendingTool != nil {
		t.Fatalf("view=%#v, %v", view, err)
	}
	if fixture.executions != 1 || fixture.lookups != 1 || fixture.model.calls != 1 {
		t.Fatalf("executions=%d model=%d", fixture.executions, fixture.model.calls)
	}
	duplicate, err := fixture.runner.NotifyExternalToolResultReady(t.Context(), externalSignal())
	if err != nil || duplicate.Run.Revision != completed.Run.Revision {
		t.Fatalf("duplicate=%#v, %v", duplicate.Run, err)
	}
	conflicting := externalSignal()
	conflicting.SignalID = "different-receipt"
	if _, err = fixture.runner.NotifyExternalToolResultReady(t.Context(), conflicting); !errors.Is(err, agent.ErrToolSignalConflict) {
		t.Fatalf("conflict = %v", err)
	}
}

func TestExternalSignalRejectsWrongIdentityCancelAndDeadline(t *testing.T) {
	for _, field := range []string{"call", "operation", "digest", "cancelled", "deadline"} {
		t.Run(field, func(t *testing.T) {
			fixture := newExternalFixture(t)
			waiting := fixture.start(t)
			signal := externalSignal()
			expected := agent.ErrToolSignalConflict
			switch field {
			case "call":
				signal.CallID = "wrong-call"
			case "operation":
				signal.OperationID = "wrong-operation"
			case "digest":
				signal.InputDigest = strings.Repeat("b", 64)
			case "cancelled":
				_, cancelErr := fixture.runtime.Cancel(t.Context(), waiting.Run.ID, waiting.Run.Revision, "stop")
				if !errors.Is(cancelErr, kernel.ErrEffectPending) {
					t.Fatalf("unknown effect cancellation=%v", cancelErr)
				}
				retained, loadErr := fixture.runtime.Load(t.Context(), waiting.Run.ID)
				if loadErr != nil || !reflect.DeepEqual(waiting, retained) {
					t.Fatalf("rejected cancel mutated snapshot: %v", loadErr)
				}
				signal.CallID = "foreign-after-denied-cancel"
			case "deadline":
				fixture.clock.now = fixture.clock.now.Add(2 * time.Minute)
				expected = kernel.ErrDeadline
			}
			if _, err := fixture.runner.NotifyExternalToolResultReady(t.Context(), signal); !errors.Is(err, expected) {
				t.Fatalf("error=%v expected=%v", err, expected)
			}
			current, err := fixture.runtime.Load(t.Context(), waiting.Run.ID)
			if err != nil || current.Run.Revision != waiting.Run.Revision {
				t.Fatalf("rejected signal mutated state: %#v, %v", current.Run, err)
			}
			if field == "deadline" {
				pending, pendingErr := fixture.runner.QueryPendingTool(t.Context(), current.Run.ID, "external-call")
				if pendingErr != nil {
					t.Fatal(pendingErr)
				}
				expired, err := fixture.runner.ResumeToolWait(t.Context(), current.Run.ID, current.Run.Revision, pending.Generation)
				if expired.Run.Status != kernel.RunStatusRunning ||
					!errors.Is(err, agent.ErrToolOutcomeUnknown) || !errors.Is(err, agent.ErrToolOutcomeOverdue) {
					t.Fatalf("unverified provider expiry must retain original operation identity: expired=%#v err=%v", expired.Run, err)
				}
			}
		})
	}
}

func TestExternalCancellationAndDeadlineCannotBeRevivedBySignals(t *testing.T) {
	for _, outcome := range []string{"cancel", "deadline"} {
		t.Run(outcome, func(t *testing.T) {
			fixture := newExternalFixture(t)
			waiting := fixture.start(t)
			original, err := fixture.runtime.LoadEffect(t.Context(), waiting.Run.Frontier)
			if err != nil {
				t.Fatal(err)
			}
			pending, err := fixture.runner.QueryPendingTool(t.Context(), waiting.Run.ID, "external-call")
			if err != nil {
				t.Fatal(err)
			}
			if outcome == "deadline" {
				fixture.clock.now = fixture.clock.now.Add(2 * time.Minute)
			}
			var group sync.WaitGroup
			var notifyErr, terminalErr error
			group.Go(func() { _, notifyErr = fixture.runner.NotifyExternalToolResultReady(t.Context(), externalSignal()) })
			group.Go(func() {
				if outcome == "cancel" {
					_, terminalErr = fixture.runtime.Cancel(t.Context(), waiting.Run.ID, waiting.Run.Revision, "cancel")
				} else {
					_, terminalErr = fixture.runner.ResumeToolWait(t.Context(), waiting.Run.ID, waiting.Run.Revision, pending.Generation)
				}
			})
			group.Wait()
			if notifyErr != nil && !errors.Is(notifyErr, kernel.ErrDeadline) {
				t.Fatal(notifyErr)
			}
			if !errors.Is(terminalErr, kernel.ErrEffectPending) && !errors.Is(terminalErr, kernel.ErrConflict) && !errors.Is(terminalErr, agent.ErrToolOutcomeUnknown) {
				t.Fatalf("unsettled operation improperly terminalized: %v", terminalErr)
			}
			current, err := fixture.runtime.Load(t.Context(), waiting.Run.ID)
			if err != nil || current.Run.Status != kernel.RunStatusRunning {
				t.Fatalf("lost original pending run: %v", err)
			}
			_, err = fixture.runtime.Cancel(t.Context(), current.Run.ID, current.Run.Revision, "cancel")
			if !errors.Is(err, kernel.ErrEffectPending) {
				t.Fatalf("unknown cancellation = %v", err)
			}
			final, err := fixture.runtime.Load(t.Context(), waiting.Run.ID)
			retained, effectErr := fixture.runtime.LoadEffect(t.Context(), waiting.Run.Frontier)
			if err != nil || effectErr != nil || !reflect.DeepEqual(current, final) || !reflect.DeepEqual(retained, original) {
				t.Fatalf("rejected cancel changed source or Effect: %v %v", err, effectErr)
			}
			view, err := agent.ViewState(final)
			if err != nil || view.Budget.Usage.ToolCalls != 0 || fixture.executions != 1 || fixture.model.calls != 1 {
				t.Fatalf("unknown effect replay/billing: %+v %v", view, err)
			}
		})
	}
}

func TestExternalWaitCommitAndReadyCommitCrashesRecover(t *testing.T) {
	for _, eventType := range []string{agent.EventToolPending, agent.EventExternalToolResultReady} {
		t.Run(eventType, func(t *testing.T) {
			fixture := newExternalFixture(t)
			fault := &modelInvocationFaultStore{Store: fixture.store, eventType: eventType, afterCommit: true}
			fixture.restart(t, fault)
			waiting, err := fixture.runner.StartRun(t.Context(), startRequest("external-run", "external-request", "compute", "test.external"))
			if eventType == agent.EventToolPending {
				if !fault.failed || err != nil && !errors.Is(err, errInjectedModelInvocationCrash) {
					t.Fatalf("wait commit ACK was not recovered: fault=%v err=%v", fault.failed, err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				fixture.ready = true
				_, err = fixture.runner.NotifyExternalToolResultReady(t.Context(), externalSignal())
				if !errors.Is(err, errInjectedModelInvocationCrash) {
					t.Fatalf("ready commit error = %v", err)
				}
			}
			fixture.restart(t, fixture.store)
			waiting, err = fixture.runtime.Load(t.Context(), "external-run")
			if err != nil {
				t.Fatal(err)
			}
			if eventType == agent.EventToolPending {
				if _, err = fixture.runner.QueryPendingTool(t.Context(), waiting.Run.ID, "external-call"); err != nil {
					t.Fatal(err)
				}
				fixture.ready = true
			}
			waiting, err = fixture.runner.NotifyExternalToolResultReady(t.Context(), externalSignal())
			if err != nil {
				t.Fatal(err)
			}
			ready, err := fixture.runner.QueryPendingTool(t.Context(), waiting.Run.ID, "external-call")
			if err != nil || ready.SignalID != externalSignal().SignalID {
				t.Fatalf("ready signal did not persist: %+v %v", ready, err)
			}
			completed, err := fixture.runner.ResumeToolWait(t.Context(), waiting.Run.ID, waiting.Run.Revision, ready.Generation)
			if err != nil || completed.Run.Status != kernel.RunStatusCompleted || fixture.executions != 1 {
				t.Fatalf("recovery=%#v, executions=%d, %v", completed.Run, fixture.executions, err)
			}
		})
	}
}
