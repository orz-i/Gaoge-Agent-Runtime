package agent

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	interactionadapter "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/adapters/interaction"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/interaction"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/plugin"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

// A denied budget gate neither creates a Run nor resolves an already
// waiting approval checkpoint.
func TestNativeRunAdmissionDenialAtStartPrepareAndApproval(t *testing.T) {
	for _, op := range []string{"start", "prepare", "approval"} {
		t.Run(op, func(t *testing.T) {
			ctx := t.Context()
			native := memory.NewStore()
			rt, err := kernel.New(kernel.Dependencies{Store: native})
			if err != nil {
				t.Fatal(err)
			}
			ledger := budget.LedgerStore(native)
			adapter, err := NewBoundedBudgetAdapter(ledger, toolAccountingPorts{})
			if err != nil {
				t.Fatal(err)
			}
			m := &permitUnsentModel{}
			physical := 0
			reg, err := tools.NewRegistry([]tools.Registration{{Definition: tools.Definition{Key: "read", Name: "read", InputSchema: json.RawMessage(`{"type":"object"}`)}, Handler: tools.HandlerFunc(func(_ context.Context, q tools.ExecutionRequest) (tools.ExecutionResult, error) {
				physical++
				return tools.ExecutionResult{Content: json.RawMessage("{}"), Receipt: tools.Receipt{ExecutionID: q.Call.ID, Disposition: "committed"}}, nil
			})}})
			if err != nil {
				t.Fatal(err)
			}
			gate, err := interaction.New(rt)
			if err != nil {
				t.Fatal(err)
			}
			policy, err := NewBoundedToolApproval(func(context.Context, tools.ExecutionRequest) (plugin.ApprovalRequirement, error) {
				return plugin.ApprovalRequired, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			r, err := NewRunner(Dependencies{Runtime: rt, Model: m, Catalog: reg, Executor: reg, Approvals: interactionadapter.New(gate), ApprovalPolicies: []plugin.ApprovalPolicy{policy}, BoundedBudget: adapter})
			if err != nil {
				t.Fatal(err)
			}
			req := StartRequest{MaxModelOutputTokens: 128, ID: "native-admission-root", Actor: kernel.ActorRef{TenantID: "tenant", ActorID: "actor"}, Thread: kernel.ThreadRef{Kind: "test", ID: "thread"}, Goal: "read", ToolKeys: []string{"read"}}
			c := budget.Coordinator{Store: ledger}
			limits := budget.Limits{MaxToolCalls: 2}
			var before kernel.Snapshot
			if op == "approval" {
				before, err = r.StartRun(ctx, req)
				if err != nil || before.Run.Status != kernel.RunStatusWaitingInput {
					t.Fatal("approval fixture", err, before.Run)
				}
			} else {
				if _, err = c.Ensure(ctx, "turn", limits); err != nil {
					t.Fatal(err)
				}
				if _, err = c.RegisterRun(ctx, "turn", req.ID, budget.RunBudget{}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err = c.CancelRoot(ctx, "turn", req.ID); err != nil {
				t.Fatal(err)
			}
			var got kernel.Snapshot
			switch op {
			case "start":
				got, err = r.StartRun(ctx, req)
			case "prepare":
				got, err = r.PrepareRun(ctx, req)
			default:
				got, err = r.ResolveApproval(ctx, req.ID, before.Run.Revision, plugin.ApprovalResponse{Decision: plugin.ApprovalApprove})
			}
			if op != "approval" {
				if !errors.Is(err, budget.ErrExhausted) || got.Run.ID != "" || physical != 0 || m.calls.Load() != 0 {
					t.Fatal("creation denial escaped native enrollment", err, got.Run)
				}
				if _, e := rt.Load(ctx, req.ID); !errors.Is(e, kernel.ErrNotFound) {
					t.Fatal("denied creation published Run", e)
				}
				return
			}
			if !errors.Is(err, budget.ErrExhausted) || got.Run.ID != req.ID || physical != 0 {
				t.Fatal("native denied operation proceeded", err, got.Run, physical)
			}
			if got.Run.Revision != before.Run.Revision || got.Checkpoint == nil || got.Checkpoint.Status != kernel.CheckpointPending || m.calls.Load() != 1 {
				t.Fatal("denied approval mutated or sampled", got.Run, got.Checkpoint)
			}
			if got.Run.Frontier != "" {
				t.Fatal("denied approval created a physical effect", got.Run.Frontier)
			}
			stopped, err := rt.Cancel(ctx, req.ID, got.Run.Revision, "elected cancellation")
			if err != nil || stopped.Run.Status != kernel.RunStatusCancelled {
				t.Fatal("original cancellation blocked", err, stopped.Run)
			}
		})
	}
}
