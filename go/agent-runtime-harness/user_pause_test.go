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
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

type pauseHarnessModelFunc func(context.Context, model.Request) (model.Response, error)

func (f pauseHarnessModelFunc) Generate(ctx context.Context, req model.Request) (model.Response, error) {
	return f(ctx, req)
}

func TestHarnessPauseResumeAndSteeringProjection(t *testing.T) {
	rt, err := kernel.New(kernel.Dependencies{Store: memory.NewStore()})
	if err != nil {
		t.Fatal(err)
	}
	queue, err := agent.NewMemoryRunInputs("harness-steer-v1")
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	registry, err := tools.NewRegistry([]tools.Registration{{
		Definition: tools.Definition{
			Key: "browser.exec", Name: "browser_exec", Description: "browser exec",
			InputSchema: json.RawMessage(`{"type":"object"}`),
		},
		Handler: tools.HandlerFunc(func(_ context.Context, req tools.ExecutionRequest) (tools.ExecutionResult, error) {
			if calls.Add(1) == 1 {
				return tools.UnsentPauseNoEffectResult(req.Call.ID, tools.NewUnsentPauseError(agent.PauseCodeBrowserDisconnected, "tab closed", nil))
			}
			return tools.ExecutionResult{
				Content: json.RawMessage(`{"ok":true}`),
				Receipt: tools.Receipt{ExecutionID: req.Call.ID, Disposition: "committed"},
			}, nil
		}),
	}})
	if err != nil {
		t.Fatal(err)
	}
	var modelCalls atomic.Int32
	direct, err := agent.NewRunner(agent.Dependencies{
		Runtime: rt,
		Model: pauseHarnessModelFunc(func(_ context.Context, req model.Request) (model.Response, error) {
			if modelCalls.Add(1) == 1 {
				return model.Response{
					ToolCalls: []tools.Call{{ID: "b1", ToolKey: "browser.exec", Name: "browser_exec", Arguments: json.RawMessage(`{}`)}},
				}, nil
			}
			return model.Response{Content: "resumed and finished"}, nil
		}),
		Catalog:  registry,
		Executor: registry,
		Inputs:   queue,
	})
	if err != nil {
		t.Fatal(err)
	}
	host, err := harness.NewRunner(harness.Dependencies{
		Runtime: rt, Agent: direct, Store: harness.NewMemoryStore(),
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	actor := kernel.ActorRef{TenantID: "t1", ActorID: "u1"}
	paused, err := host.StartAgentTurn(ctx, harness.StartRequest{
		HostThread: harness.HostRef{Kind: "conversation", ID: "th-pause"},
		HostTurn:   harness.HostRef{Kind: "turn", ID: "turn-1"},
		Actor:      actor,
		Thread:     kernel.ThreadRef{Kind: "conversation", ID: "th-pause"},
		Goal:       "run browser task",
		Config:     harness.ConfigSnapshot{AgentSpec: harness.AgentSpec{Model: "m1", ToolKeys: []string{"browser.exec"}}},
	})
	if err != nil {
		t.Fatalf("StartAgentTurn failed: %v", err)
	}
	if paused.Turn.Status != harness.TurnPausedUser || paused.Turn.ErrorCode != agent.PauseCodeBrowserDisconnected {
		t.Fatalf("expected TurnPausedUser, got %+v", paused.Turn)
	}

	// Wrong revision must conflict.
	if _, err := host.ResumePausedTurn(ctx, paused.Turn.ID, paused.Turn.Revision+1, agent.ResumePausedRequest{}); !errors.Is(err, harness.ErrConflict) {
		t.Fatalf("expected ErrConflict on stale revision, got %v", err)
	}

	// ResumePausedTurn with steering note.
	resumed, err := host.ResumePausedTurn(ctx, paused.Turn.ID, paused.Turn.Revision, agent.ResumePausedRequest{
		SteeringID:   "note-1",
		SteeringNote: "Keep output concise",
	})
	if err != nil {
		t.Fatalf("ResumePausedTurn failed: %v", err)
	}
	if resumed.Turn.Status != harness.TurnRunning {
		t.Fatalf("expected TurnRunning after ResumePausedTurn, got %s", resumed.Turn.Status)
	}

	// Drive to completion via ResumeTurn.
	finished, err := host.ResumeTurn(ctx, resumed.Turn.ID)
	if err != nil {
		t.Fatalf("ResumeTurn failed: %v", err)
	}
	if finished.Turn.Status != harness.TurnCompleted {
		t.Fatalf("expected TurnCompleted, got %s", finished.Turn.Status)
	}
	var steeringFound bool
	for _, item := range finished.Items {
		if item.Kind == harness.ItemUserSteering && strings.Contains(string(item.Payload), "Keep output concise") {
			steeringFound = true
		}
	}
	if !steeringFound {
		t.Fatalf("expected ItemUserSteering projected in turn items: %+v", finished.Items)
	}
}
