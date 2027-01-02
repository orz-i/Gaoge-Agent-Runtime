package harness_test

import (
	"errors"
	"testing"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	interactionadapter "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/adapters/interaction"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/interaction"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/plugin"
)

func TestNativeCancellationRejectsStaleApproval(t *testing.T) {
	runtime := newFeatureInvocationRuntime(t)
	store := harness.NewMemoryStore()
	policy, err := harness.NewFrozenApprovalPolicy(store)
	if err != nil {
		t.Fatal(err)
	}
	registry := newApprovalTestRegistry(t)
	approvals, err := interaction.New(runtime)
	if err != nil {
		t.Fatal(err)
	}
	client := &approvalTestModel{}
	feature, err := agent.NewRunner(agent.Dependencies{Runtime: runtime, Model: client, Catalog: registry, Executor: registry, Approvals: interactionadapter.New(approvals), ApprovalPolicies: []plugin.ApprovalPolicy{policy}, Limits: agent.Limits{MaxLLMCalls: 3, MaxToolCalls: 2}})
	if err != nil {
		t.Fatal(err)
	}
	runner, err := harness.NewRunner(harness.Dependencies{Runtime: runtime, Agent: feature, Store: store, Clock: approvalTestClock{}, Catalog: registry})
	if err != nil {
		t.Fatal(err)
	}
	config := harness.ConfigSnapshot{ToolPolicies: []harness.ToolPolicySnapshot{{Key: approvalTestToolKey, DefinitionVersion: "v1", ApprovalCapability: approvalTestCapabilityPerCall, ApprovalMode: "always"}}, AgentSpec: harness.AgentSpec{MaxModelOutputTokens: 128, ToolKeys: []string{approvalTestToolKey}}}
	waiting := startApprovalHarness(t, runner, config)
	checkpoint := latestApprovalCheckpoint(t, waiting)
	root, ok := harness.TopLevelInvocation(waiting)
	if !ok {
		t.Fatal("missing top Invocation")
	}
	if _, created, err := store.AppendItem(t.Context(), harness.Item{ID: "old-cancel-fence", TurnID: waiting.Turn.ID,
		RunID: root.ExecutionRefID, Kind: harness.ItemDiagnostic, Status: harness.ItemStarted, ParentItemID: "harness.cancel.fence"}); created || !errors.Is(err, harness.ErrConflict) {
		t.Fatalf("retired cancel origin accepted: %v", err)
	}
	before := client.calls
	stopped, err := runner.Cancel(t.Context(), waiting.Turn.ID, "operator cancelled")
	if err != nil || stopped.Turn.Status != harness.TurnCancelled {
		t.Fatalf("native cancellation: %+v %v", stopped.Turn, err)
	}
	_, resolveErr := runner.ResolveApproval(t.Context(), waiting.Turn.ID, harness.ResolveApprovalRequest{CheckpointID: checkpoint, Decision: harness.ApprovalApprove})
	if resolveErr == nil || client.calls != before {
		t.Fatalf("stale approval dispatched: err=%v modelCalls=%d->%d", resolveErr, before, client.calls)
	}
}

func TestNativeCancellationRejectsStaleAllowance(t *testing.T) {
	runtime, err := kernel.New(kernel.Dependencies{Store: memory.NewStore(), Clock: fixedClock{}})
	if err != nil {
		t.Fatal(err)
	}
	completion := &allowanceCompletionPolicy{}
	native, err := agent.NewRunner(agent.Dependencies{Runtime: runtime, Model: directModel{}, CompletionPolicies: []agent.CompletionPolicy{completion}, Limits: agent.Limits{MaxLLMCalls: 4, MaxToolCalls: 6}})
	if err != nil {
		t.Fatal(err)
	}
	store := harness.NewMemoryStore()
	runner, err := harness.NewRunner(harness.Dependencies{Runtime: runtime, Agent: native, Store: store, Clock: fixedClock{}})
	if err != nil {
		t.Fatal(err)
	}
	request := testStartRequest()
	request.CallAllowance = &agent.CallAllowance{LLMCalls: 1}
	paused, err := runner.StartAgentTurn(t.Context(), request)
	if err != nil || paused.Turn.Status != harness.TurnPausedBudget {
		t.Fatalf("setup pause=%s err=%v", paused.Turn.Status, err)
	}
	owner, ok := harness.TopLevelInvocation(paused)
	if !ok {
		t.Fatal("missing Invocation")
	}
	stopped, err := runner.Cancel(t.Context(), paused.Turn.ID, "operator cancelled")
	if err != nil || stopped.Turn.Status != harness.TurnCancelled {
		t.Fatalf("native cancellation: %+v %v", stopped.Turn, err)
	}
	_, grantErr := runner.GrantCallAllowance(t.Context(), paused.Turn.ID, paused.Turn.Revision, agent.CallAllowance{LLMCalls: 1})
	state, err := runtime.Load(t.Context(), owner.ExecutionRefID)
	if grantErr == nil || err != nil || state.Run.Status != kernel.RunStatusCancelled {
		t.Fatalf("stale allowance reopened cancelled Run: err=%v load=%v run=%s", grantErr, err, state.Run.Status)
	}
}
