package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

func TestKernelStoreRetainsBudgetPauseAcrossReopenAndCASGrant(t *testing.T) {
	t.Parallel()
	db := openKernelStoreTestDB(t)
	calls, effects := 0, 0
	registry, err := tools.NewRegistry([]tools.Registration{{
		Definition: tools.Definition{Key: "lookup", Name: "Lookup", InputSchema: json.RawMessage(`{"type":"object"}`)},
		Handler: tools.HandlerFunc(func(_ context.Context, req tools.ExecutionRequest) (tools.ExecutionResult, error) {
			effects++
			return tools.ExecutionResult{Content: json.RawMessage(`{"ok":true}`), Receipt: tools.Receipt{ExecutionID: req.Call.ID, Disposition: "committed"}}, nil
		}),
	}})
	if err != nil {
		t.Fatal(err)
	}
	newLoop := func() *agent.Runner {
		t.Helper()
		rt, err := kernel.New(kernel.Dependencies{Store: NewKernelStore(db)})
		if err != nil {
			t.Fatal(err)
		}
		runner, err := agent.NewRunner(agent.Dependencies{
			Runtime: rt, Model: nativePostgresModel{calls: &calls}, Catalog: registry, Executor: registry, DeferResumption: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		return runner
	}
	ctx := t.Context()
	first := newLoop()
	paused, err := first.StartRun(ctx, agent.StartRequest{
		MaxModelOutputTokens: 128,
		ID:                   "durable-budget-run", Actor: kernel.ActorRef{TenantID: "tenant", ActorID: "operator"},
		Thread: kernel.ThreadRef{Kind: "conversation", ID: "thread"},
		Goal:   "continue after allowance grant", ToolKeys: []string{"lookup"},
		CallAllowance: &agent.CallAllowance{LLMCalls: 1, ToolCalls: 2},
		Limits:        agent.Limits{MaxLLMCalls: 4, MaxToolCalls: 4},
	})
	if err != nil || paused.Run.Status != kernel.RunStatusPausedBudget || paused.Run.EndedAt != nil || calls != 1 || effects != 1 {
		t.Fatalf("native allowance pause: %+v model=%d tool=%d err=%v", paused.Run, calls, effects, err)
	}
	restored := newLoop()
	loaded, err := restored.LoadRun(ctx, paused.Run.ID)
	if err != nil || loaded.Run.Status != kernel.RunStatusPausedBudget || string(loaded.State) != string(paused.State) || loaded.Run.Revision != paused.Run.Revision {
		t.Fatalf("reopen lost allowance pause: %+v %v", loaded.Run, err)
	}
	increment := agent.CallAllowance{LLMCalls: 1}
	granted, err := restored.GrantCallAllowance(ctx, loaded.Run.ID, loaded.Run.Revision, increment)
	if err != nil || granted.Run.Status != kernel.RunStatusRunning || granted.Run.EndedAt != nil {
		t.Fatalf("grant: %+v %v", granted.Run, err)
	}
	if _, err = first.GrantCallAllowance(ctx, paused.Run.ID, paused.Run.Revision, increment); !errors.Is(err, kernel.ErrConflict) {
		t.Fatalf("stale allowance CAS accepted: %v", err)
	}
	replay := newLoop()
	observed, err := replay.LoadRun(ctx, paused.Run.ID)
	if err != nil || observed.Run.Revision != granted.Run.Revision || string(observed.State) != string(granted.State) {
		t.Fatalf("reopen lost granted allowance: %+v %v", observed.Run, err)
	}
	completed, err := replay.Resume(ctx, observed.Run.ID, observed.Run.Revision)
	if err != nil || completed.Run.Status != kernel.RunStatusCompleted || calls != 2 || effects != 1 {
		t.Fatalf("resumption used wrong operation: %+v model=%d tool=%d err=%v", completed.Run, calls, effects, err)
	}
}
