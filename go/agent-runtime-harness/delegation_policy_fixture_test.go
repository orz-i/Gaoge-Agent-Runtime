package harness

import (
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
)

type delegationPolicyFixture struct {
	runner  *Runner
	store   *MemoryStore
	runtime *kernel.Runtime
	parent  Invocation
	turn    Turn
}

func newDelegationPolicyFixture(t *testing.T, request agent.StartRequest) delegationPolicyFixture {
	t.Helper()
	runtime, err := kernel.New(kernel.Dependencies{Store: memory.NewStore()})
	if err != nil {
		t.Fatal(err)
	}
	local, err := agent.NewRunner(agent.Dependencies{Runtime: runtime, Model: nestedModelTestClient{}})
	if err != nil {
		t.Fatal(err)
	}
	request.ID, request.Goal = "root", "delegate"
	request.Actor = kernel.ActorRef{TenantID: "tenant", ActorID: "actor"}
	request.Thread = kernel.ThreadRef{Kind: "conversation", ID: "policy-thread"}
	run, err := local.PrepareRun(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	store := NewMemoryStore()
	turn := Turn{ID: "policy-turn"}
	owner := Invocation{ID: "root-owner", TurnID: turn.ID, ExecutionRefID: run.Run.ID}
	return delegationPolicyFixture{runner: &Runner{store: store, runtime: runtime, agent: local},
		store: store, runtime: runtime, turn: turn, parent: owner}
}
