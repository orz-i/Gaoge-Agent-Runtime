package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

func TestNativeWrongToolReceiptCannotConsumePendingCall(t *testing.T) {
	rt, err := kernel.New(kernel.Dependencies{Store: memory.NewStore()})
	if err != nil {
		t.Fatal(err)
	}
	m := &lateModel{invokeTool: true}
	effects := 0
	catalog, err := tools.NewRegistry([]tools.Registration{{
		Definition: tools.Definition{Key: "slow", Name: "Slow", InputSchema: json.RawMessage(`{"type":"object"}`)},
		Handler: tools.HandlerFunc(func(_ context.Context, request tools.ExecutionRequest) (tools.ExecutionResult, error) {
			effects++
			return tools.ExecutionResult{Content: json.RawMessage(`{"ok":true}`),
				Receipt: tools.Receipt{ExecutionID: "not-" + request.Call.ID, Disposition: "committed"}}, nil
		}),
	}})
	if err != nil {
		t.Fatal(err)
	}
	runner, err := agent.NewRunner(agent.Dependencies{
		Runtime: rt, Model: m, Catalog: catalog, Executor: catalog,
		RunExecution: &agent.RunExecution{OwnerID: "worker", LeaseDuration: 2 * time.Minute},
	})
	if err != nil {
		t.Fatal(err)
	}
	staged, e := runner.StartRun(t.Context(), agent.StartRequest{
		MaxModelOutputTokens: 128,
		ID:                   "wrong-receipt", Actor: kernel.ActorRef{TenantID: "p", ActorID: "a"},
		Thread: kernel.ThreadRef{Kind: "conversation", ID: "t"}, Goal: "do slow Tool", ToolKeys: []string{"slow"},
	})
	if !errors.Is(e, agent.ErrToolOutcomeUnknown) || !errors.Is(e, agent.ErrToolReceiptMismatch) ||
		staged.Run.Status != kernel.RunStatusRunning || effects != 1 {
		t.Fatalf("mismatched receipt was accepted: status=%s effects=%d err=%v", staged.Run.Status, effects, e)
	}
	var persisted struct {
		ToolDispatchID string `json:"toolDispatchID"`
	}
	if err = json.Unmarshal(staged.State, &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.ToolDispatchID != "late-call" {
		t.Fatalf("lost durable dispatch intent: %+v", persisted)
	}
	if _, e = runner.Resume(t.Context(), staged.Run.ID, staged.Run.Revision); !errors.Is(e, agent.ErrToolOutcomeUnknown) || effects != 1 {
		t.Fatalf("mismatched result was retried as a physical Tool effect: %v effects=%d", e, effects)
	}
	if _, e = runner.ReconcileToolOutcome(t.Context(), staged.Run.ID, staged.Run.Revision, "late-call"); !errors.Is(e, agent.ErrToolVerificationRequired) {
		t.Fatalf("missing trusted verifier silently accepted: %v", e)
	}
}

func TestNativePendingToolNeedsVerifiedResultBeforeReentry(t *testing.T) {
	t.Run("owned", func(t *testing.T) { nativePendingToolReceipt(t, false) })
	t.Run("parented-borrowed-lease", func(t *testing.T) { nativePendingToolReceipt(t, true) })
}

func nativePendingToolReceipt(t *testing.T, parented bool) {
	t.Helper()
	rt, err := kernel.New(kernel.Dependencies{Store: memory.NewStore()})
	if err != nil {
		t.Fatal(err)
	}
	effects := 0
	m := &lateModel{invokeTool: true}
	catalog, err := tools.NewRegistry([]tools.Registration{{
		Definition: tools.Definition{Key: "slow", Name: "Slow", InputSchema: json.RawMessage(`{"type":"object"}`)},
		Handler: tools.HandlerFunc(func(_ context.Context, request tools.ExecutionRequest) (tools.ExecutionResult, error) {
			effects++ // the handler may have caused a non-idempotent effect
			return tools.ExecutionResult{Content: json.RawMessage(`{"status":"pending"}`),
				Receipt: tools.Receipt{ExecutionID: request.Call.ID, Disposition: tools.ReceiptDispositionPending}}, nil
		}),
	}})
	if err != nil {
		t.Fatal(err)
	}
	verifyCalls := 0
	deps := agent.Dependencies{
		Runtime: rt, Model: m, Catalog: catalog, Executor: catalog,
		RunExecution: &agent.RunExecution{OwnerID: "native", LeaseDuration: 2 * time.Minute},
		ToolOutcomeVerifier: agent.ToolOutcomeVerifierFunc(func(_ context.Context, request tools.ExecutionRequest) (tools.ExecutionResult, error) {
			verifyCalls++
			if verifyCalls == 1 {
				return tools.ExecutionResult{}, errors.New("provider lookup temporarily unavailable")
			}
			if verifyCalls == 2 {
				return tools.ExecutionResult{Content: json.RawMessage(`{"ok":true}`),
					Receipt: tools.Receipt{ExecutionID: "wrong-call-id", Disposition: "committed"}}, nil
			}
			if effects != 1 || request.Call.ID != "late-call" {
				return tools.ExecutionResult{}, errors.New("provider did not confirm this operation")
			}
			return tools.ExecutionResult{Content: json.RawMessage(`{"ok":true}`),
				Receipt: tools.Receipt{ExecutionID: request.Call.ID, Disposition: "committed"}}, nil
		}),
	}
	runner, err := agent.NewRunner(deps)
	if err != nil {
		t.Fatal(err)
	}
	request := agent.StartRequest{
		MaxModelOutputTokens: 128, ID: "pending-native", Actor: kernel.ActorRef{TenantID: "p", ActorID: "a"},
		Thread: kernel.ThreadRef{Kind: "conversation", ID: "t"}, Goal: "pending Tool", ToolKeys: []string{"slow"}}
	var first kernel.Snapshot
	var e error
	var lease kernel.ExecutionLease
	if parented {
		request.LogicalParentRunID = "parent"
		request.OriginFingerprint = agent.FrozenOriginFingerprint([]byte(`{"source":"parent"}`))
		if _, e = rt.Create(t.Context(), kernel.CreateRequest{ID: request.LogicalParentRunID, Kind: "agent", Actor: request.Actor, Thread: request.Thread, Goal: "parent", State: json.RawMessage(`{}`)}); e != nil {
			t.Fatal(e)
		}
		prepared, prepareErr := runner.PrepareRun(t.Context(), request)
		if prepareErr != nil {
			t.Fatal(prepareErr)
		}
		lease, e = rt.AcquireExecution(t.Context(), kernel.ExecutionAcquireRequest{RunID: prepared.Run.ID, OwnerID: "caller", LeaseDuration: 3 * time.Minute})
		if e != nil {
			t.Fatal(e)
		}
		deps.Runtime, e = rt.WithExecution(lease)
		if e != nil {
			t.Fatal(e)
		}
		runner, e = agent.NewRunner(deps)
		if e != nil {
			t.Fatal(e)
		}
		first, e = runner.Resume(t.Context(), prepared.Run.ID, prepared.Run.Revision)
	} else {
		first, e = runner.StartRun(t.Context(), request)
	}
	if e != nil || first.Run.Status != kernel.RunStatusRunning || effects != 1 {
		t.Fatalf("native pending Tool failed: %+v effects=%d err=%v", first.Run, effects, e)
	}
	var persisted struct {
		ToolDispatchID string `json:"toolDispatchID"`
	}
	if e = json.Unmarshal(first.State, &persisted); e != nil || persisted.ToolDispatchID != "late-call" {
		t.Fatalf("Pending lost durable operation identity: %+v err=%v", persisted, e)
	}
	original, e := rt.LoadEffect(t.Context(), first.Run.Frontier)
	if e != nil || original.RunID != first.Run.ID || original.Phase != kernel.EffectPending || len(original.Outcome) != 0 {
		t.Fatalf("wrong original Effect: %v err=%v", original, e)
	}
	if _, e = runner.Resume(t.Context(), first.Run.ID, first.Run.Revision); !errors.Is(e, agent.ErrToolOutcomeUnknown) || effects != 1 {
		t.Fatalf("unverified result was accepted: %v effects=%d", e, effects)
	}
	if parented {
		if e = deps.Runtime.RequireExecution(t.Context(), first.Run.ID); e != nil || verifyCalls != 1 {
			t.Fatalf("read-only lookup released borrowed lease: %v calls=%d", e, verifyCalls)
		}
		if retained, e := rt.LoadEffect(t.Context(), original.ID); e != nil || !reflect.DeepEqual(retained, original) {
			t.Fatalf("unknown Tool changed original Effect: %v %v", retained, e)
		}
	}
	// Failed and mismatched verification preserve the original Effect.
	if _, e = runner.ReconcileToolOutcome(t.Context(), first.Run.ID, first.Run.Revision, "late-call"); !errors.Is(e, agent.ErrToolReceiptMismatch) || effects != 1 {
		t.Fatalf("wrong provider receipt was committed: err=%v effects=%d", e, effects)
	}
	completed, e := runner.ReconcileToolOutcome(t.Context(), first.Run.ID, first.Run.Revision, "late-call")
	if e != nil || completed.Run.Status != kernel.RunStatusRunning || effects != 1 || verifyCalls != 3 {
		t.Fatalf("trusted Pending reconciliation failed: %+v effects=%d verification=%d err=%v", completed.Run, effects, verifyCalls, e)
	}
	done, e := runner.Resume(t.Context(), completed.Run.ID, completed.Run.Revision)
	if e != nil || done.Run.Status != kernel.RunStatusCompleted || effects != 1 {
		t.Fatalf("pending Tool was replayed after verified receipt: %+v effects=%d err=%v", done.Run, effects, e)
	}
	if parented {
		if err := rt.ReleaseExecution(t.Context(), lease); err != nil {
			t.Fatalf("Agent released its caller's lease: %v", err)
		}
	}
}
