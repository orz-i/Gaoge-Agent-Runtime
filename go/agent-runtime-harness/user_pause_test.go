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
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

type pauseHarnessModelFunc func(context.Context, model.Request) (model.Response, error)

func (f pauseHarnessModelFunc) Generate(ctx context.Context, req model.Request) (model.Response, error) {
	return f(ctx, req)
}

func acceptedPauseFixture(t *testing.T) (*harness.Runner, *kernel.Runtime, harness.Snapshot) {
	t.Helper()
	store := &auditMessageFaultOnce{Store: harness.NewMemoryStore()}
	host, rt := newResumeTurnHarness(t, memory.NewStore(), store, directModel{}, newResumeTurnClock(), nil)
	req := testStartRequest()
	req.InputMessage = &harness.HostRef{Kind: testMessageKind, ID: "pause-input"}
	if _, err := host.StartAgentTurn(t.Context(), req); err == nil || !store.failed {
		t.Fatalf("expected interruption before root creation, got %v", err)
	}
	accepted, err := host.Load(t.Context(), harnessTurnID(t))
	if err != nil || accepted.Turn.Status != harness.TurnAccepted || len(accepted.Invocations) != 1 || accepted.Invocations[0].Status != harness.InvocationAccepted {
		t.Fatalf("accepted snapshot = %+v, error = %v", accepted, err)
	}
	return host, rt, accepted
}

func TestPauseAcceptedTurnAtIdleRoot(t *testing.T) {
	host, rt, accepted := acceptedPauseFixture(t)
	direct, err := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: directModel{}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, turn, req := t.Context(), accepted.Turn, testStartRequest()
	runID := accepted.Invocations[0].ExecutionRefID
	prepared, err := direct.PrepareRun(ctx, agent.StartRequest{
		MaxModelOutputTokens: 128,
		ID:                   runID, RequestID: turn.ID, Actor: req.Actor, Thread: req.Thread, Goal: req.Goal, Model: req.Config.Model,
	})
	if err != nil || prepared.Run.Status != kernel.RunStatusRunning || prepared.Run.Frontier != "" {
		t.Fatalf("idle root = %+v, error = %v", prepared.Run, err)
	}
	if _, err := host.PauseTurn(ctx, turn.ID, turn.Revision+1, agent.PauseRequest{}); !errors.Is(err, harness.ErrConflict) {
		t.Fatalf("stale pause = %v", err)
	}
	paused, err := host.PauseTurn(ctx, turn.ID, turn.Revision, agent.PauseRequest{Reason: "review"})
	if err != nil || paused.Turn.Status != harness.TurnPausedUser || paused.Invocations[0].Status != harness.InvocationPausedUser {
		t.Fatalf("pause = %+v, error = %v", paused, err)
	}
	root, err := rt.Load(ctx, runID)
	if err != nil || root.Run.Status != kernel.RunStatusPausedUser || root.Run.ErrorDetail != "review" {
		t.Fatalf("paused root = %+v, error = %v", root.Run, err)
	}
	resumed, err := host.ResumePausedTurn(ctx, turn.ID, paused.Turn.Revision, agent.ResumePausedRequest{})
	if err != nil || resumed.Turn.Status != harness.TurnRunning || resumed.Invocations[0].Status != harness.InvocationRunning || resumed.Invocations[0].ExecutionRefID != runID {
		t.Fatalf("resume = %+v, error = %v", resumed, err)
	}
	finished, err := host.ResumeTurn(ctx, turn.ID)
	if err != nil || finished.Turn.Status != harness.TurnCompleted || finished.Output == nil || string(finished.Output.Content) != `"direct answer"` {
		t.Fatalf("finish = %+v, error = %v", finished.Turn, err)
	}
}

func TestPauseAcceptedTurnBeforeRootCreation(t *testing.T) {
	host, rt, before := acceptedPauseFixture(t)
	ctx, turn := t.Context(), before.Turn
	_, err := host.PauseTurn(ctx, turn.ID, turn.Revision, agent.PauseRequest{})
	if !errors.Is(err, harness.ErrConflict) || !errors.Is(err, kernel.ErrNotFound) {
		t.Fatalf("undispatched pause = %v", err)
	}
	after, err := host.Load(ctx, turn.ID)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("pause changed undispatched admission = %+v, error = %v", after, err)
	}
	cancelled, err := host.Cancel(ctx, turn.ID, "withdraw")
	if err != nil || cancelled.Turn.Status != harness.TurnCancelled || cancelled.Invocations[0].Status != harness.InvocationCancelled {
		t.Fatalf("cancel = %+v, error = %v", cancelled, err)
	}
	if _, err := rt.Load(ctx, before.Invocations[0].ExecutionRefID); !errors.Is(err, kernel.ErrNotFound) {
		t.Fatalf("unexpected physical root after cancellation, error = %v", err)
	}
}

func TestPauseAcceptedTurnDuringModelDispatch(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	entered, release := make(chan string, 1), make(chan struct{})
	var modelCalls, toolCalls atomic.Int32
	client := pauseHarnessModelFunc(func(ctx context.Context, req model.Request) (model.Response, error) {
		if modelCalls.Add(1) != 1 {
			return model.Response{}, errors.New("model dispatch replayed")
		}
		entered <- req.RunID
		select {
		case <-release:
			return model.Response{ToolCalls: []tools.Call{{ID: "call-1", ToolKey: "finish", Arguments: json.RawMessage(`{}`)}}}, nil
		case <-ctx.Done():
			return model.Response{}, ctx.Err()
		}
	})
	registry, err := tools.NewRegistry([]tools.Registration{{
		Definition: tools.Definition{Key: "finish", Name: "finish", Terminal: true, InputSchema: json.RawMessage(`{"type":"object"}`)},
		Handler: tools.HandlerFunc(func(_ context.Context, req tools.ExecutionRequest) (tools.ExecutionResult, error) {
			toolCalls.Add(1)
			return tools.ExecutionResult{Content: json.RawMessage(`{"done":true}`), Receipt: tools.Receipt{ExecutionID: req.Call.ID, Disposition: "committed"}}, nil
		}),
	}})
	if err != nil {
		t.Fatal(err)
	}
	host, rt := newResumeTurnHarness(t, memory.NewStore(), harness.NewMemoryStore(), client, newResumeTurnClock(), func(d *agent.Dependencies) {
		d.Catalog, d.Executor = registry, registry
	})
	req := testStartRequest()
	req.Config.ToolKeys = []string{"finish"}
	done := make(chan error, 1)
	go func() {
		_, err := host.StartAgentTurn(ctx, req)
		done <- err
	}()
	var runID string
	select {
	case runID = <-entered:
	case err := <-done:
		t.Fatalf("start returned before model dispatch: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	accepted, err := host.Load(ctx, harnessTurnID(t))
	if err != nil || accepted.Turn.Status != harness.TurnAccepted || accepted.Invocations[0].Status != harness.InvocationAccepted {
		t.Fatalf("before pause = %+v, error = %v", accepted, err)
	}
	active, err := rt.Load(ctx, runID)
	if err != nil || active.Run.Status != kernel.RunStatusRunning || active.Run.Frontier == "" {
		t.Fatalf("active root = %+v, error = %v", active.Run, err)
	}
	turn := accepted.Turn
	marked, err := host.PauseTurn(ctx, turn.ID, turn.Revision, agent.PauseRequest{Reason: "before finish"})
	if err != nil || marked.Turn.Status != harness.TurnRunning || marked.Invocations[0].Status != harness.InvocationRunning {
		t.Fatalf("deferred pause = %+v, error = %v", marked, err)
	}
	current, err := rt.Load(ctx, runID)
	if err != nil || current.Run.Status != kernel.RunStatusRunning || current.Run.Frontier != active.Run.Frontier {
		t.Fatalf("pause moved frontier = %+v, error = %v", current.Run, err)
	}
	view, err := agent.ViewState(current)
	if err != nil || !view.PauseRequested || view.PauseReason != "before finish" {
		t.Fatalf("deferred request = %+v, error = %v", view, err)
	}
	close(release)
	// Pause fences the old worker. It may still record the original receipt,
	// but only a fresh execution lease can consume it and reach the boundary.
	select {
	case err := <-done:
		if !errors.Is(err, kernel.ErrExecutionConflict) {
			t.Fatalf("start after model returned: %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	recorded, err := rt.LoadEffect(ctx, active.Run.Frontier)
	if err != nil || recorded.Kind != "model" || recorded.Phase != kernel.EffectRecorded || len(recorded.Outcome) == 0 {
		t.Fatalf("recorded model effect = %+v, error = %v", recorded, err)
	}
	paused, err := host.ResumeTurn(ctx, turn.ID)
	if err != nil || paused.Turn.Status != harness.TurnPausedUser || paused.Invocations[0].Status != harness.InvocationPausedUser || modelCalls.Load() != 1 || toolCalls.Load() != 0 {
		t.Fatalf("safe boundary = %+v, model=%d tool=%d error=%v", paused.Turn, modelCalls.Load(), toolCalls.Load(), err)
	}
	effect, err := rt.LoadEffect(ctx, active.Run.Frontier)
	if err != nil || effect.Phase != kernel.EffectConsumed || !reflect.DeepEqual(effect.Outcome, recorded.Outcome) {
		t.Fatalf("original model effect = %+v, error = %v", effect, err)
	}
	if _, err := host.ResumePausedTurn(ctx, turn.ID, paused.Turn.Revision, agent.ResumePausedRequest{}); err != nil {
		t.Fatal(err)
	}
	finished, err := host.ResumeTurn(ctx, turn.ID)
	if err != nil || finished.Turn.Status != harness.TurnCompleted || modelCalls.Load() != 1 || toolCalls.Load() != 1 {
		t.Fatalf("finish = %+v, model=%d tool=%d error=%v", finished.Turn, modelCalls.Load(), toolCalls.Load(), err)
	}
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
		Config:     harness.ConfigSnapshot{AgentSpec: harness.AgentSpec{MaxModelOutputTokens: 128, Model: "m1", ToolKeys: []string{"browser.exec"}}},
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
