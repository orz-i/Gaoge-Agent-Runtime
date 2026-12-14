package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/jsoncontract"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

func TestUserPauseDuringInFlightModelDefersThenResumesWithSteering(t *testing.T) {
	rt, _ := newTestRuntimeAndApprovals(t)
	queue, err := agent.NewMemoryRunInputs("pause-inputs-v1")
	if err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan string, 1), make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	var modelCalls atomic.Int32
	client := progressModelFunc(func(ctx context.Context, req model.Request) (model.Response, error) {
		n := modelCalls.Add(1)
		if n == 1 {
			entered <- req.RunID
			select {
			case <-release:
			case <-ctx.Done():
				return model.Response{}, ctx.Err()
			}
			// Return a tool call so the next boundary is right before tool dispatch.
			return model.Response{
				Content: "calling tool next",
				ToolCalls: []tools.Call{{
					ID:        "call-1",
					ToolKey:   "echo",
					Name:      "echo",
					Arguments: json.RawMessage(`{"text":"hello"}`),
				}},
			}, nil
		}
		// After resume, verify steering note arrived AFTER tool return (valid transcript order).
		var sawTool, sawSteering bool
		for _, msg := range req.Messages {
			if msg.Role == model.RoleTool {
				sawTool = true
			}
			if msg.Role == model.RoleUser && strings.Contains(model.TextValue(msg.Content), "Focus on edge cases") {
				if !sawTool {
					t.Errorf("steering message appeared before tool result: %+v", req.Messages)
				}
				sawSteering = true
			}
		}
		if !sawSteering {
			t.Errorf("resume steering note missing from second model call: %+v", req.Messages)
		}
		return model.Response{Content: "completed with steering"}, nil
	})
	var toolCalls atomic.Int32
	registry, err := tools.NewRegistry([]tools.Registration{{
		Definition: tools.Definition{
			Key: "echo", Name: "echo", Description: "echo",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}}}`),
		},
		Handler: tools.HandlerFunc(func(_ context.Context, req tools.ExecutionRequest) (tools.ExecutionResult, error) {
			toolCalls.Add(1)
			return tools.ExecutionResult{
				Content: json.RawMessage(`{"ok":true}`),
				Receipt: tools.Receipt{ExecutionID: req.Call.ID, Disposition: "committed"},
			}, nil
		}),
	}})
	if err != nil {
		t.Fatal(err)
	}
	runner, err := agent.NewRunner(agent.Dependencies{
		Runtime: rt, Model: client, Catalog: registry, Executor: registry, Inputs: queue,
	})
	if err != nil {
		t.Fatal(err)
	}
	req := startRequest("pause-inflight-run", "pause-inflight-req", "initial task")
	req.ToolKeys = []string{"echo"}
	done := make(chan error, 1)
	go func() {
		_, runErr := runner.StartRun(ctx, req)
		done <- runErr
	}()

	runID := <-entered
	active, err := rt.Load(ctx, runID)
	if err != nil {
		t.Fatal(err)
	}
	// Request pause while model invocation 1 is still in-flight (Frontier != "").
	marked, err := runner.Pause(ctx, runID, active.Run.Revision, agent.PauseRequest{Reason: "review before tools"})
	if err != nil {
		t.Fatalf("in-flight Pause failed: %v", err)
	}
	if marked.Run.Status != kernel.RunStatusRunning {
		t.Fatalf("expected running while in-flight effect finishes, got %s", marked.Run.Status)
	}
	markedView, err := agent.ViewState(marked)
	if err != nil || !markedView.PauseRequested || markedView.PauseReason != "review before tools" {
		t.Fatalf("expected PauseRequested=true, got %+v err=%v", markedView, err)
	}
	// Also enqueue a run input to verify PauseRequest takes precedence over queued inputs.
	if _, err := queue.Submit(ctx, marked.Run, "queued-1", "extra queued note"); err != nil {
		t.Fatalf("submit queued input: %v", err)
	}

	close(release)
	<-done

	// Drive continuation wakeup after the in-flight model receipt committed.
	latestAfterReceipt, err := rt.Load(ctx, runID)
	if err != nil {
		t.Fatal(err)
	}
	paused, err := runner.Resume(ctx, runID, latestAfterReceipt.Run.Revision)
	if err != nil {
		t.Fatalf("Resume after pause request failed: %v", err)
	}
	if paused.Run.Status != kernel.RunStatusPausedUser {
		t.Fatalf("expected paused_user at step boundary, got %s", paused.Run.Status)
	}
	if toolCalls.Load() != 0 {
		t.Fatalf("tool call must not execute after pause was requested, got %d", toolCalls.Load())
	}
	if modelCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 model call before pause, got %d", modelCalls.Load())
	}

	// Execution lease acquisition must be refused while paused_user.
	if _, leaseErr := rt.AcquireExecution(ctx, kernel.ExecutionAcquireRequest{
		RunID: runID, OwnerID: "rogue-worker", LeaseDuration: time.Minute,
	}); !errors.Is(leaseErr, kernel.ErrExecutionConflict) {
		t.Fatalf("expected ErrExecutionConflict on paused_user acquire, got %v", leaseErr)
	}

	// ResumePaused with a steering note (queued while PendingCalls is non-empty!).
	resumed, err := runner.ResumePaused(ctx, runID, paused.Run.Revision, agent.ResumePausedRequest{
		SteeringID:   "steer-1",
		SteeringNote: "Focus on edge cases",
	})
	if err != nil {
		t.Fatalf("ResumePaused failed: %v", err)
	}
	if resumed.Run.Status != kernel.RunStatusRunning {
		t.Fatalf("expected running after ResumePaused, got %s", resumed.Run.Status)
	}
	resumedView, err := agent.ViewState(resumed)
	if err != nil || len(resumedView.PendingSteering) != 1 || resumedView.AppliedSteeringCount != 1 {
		t.Fatalf("expected PendingSteering queued across tool batch, got %+v err=%v", resumedView, err)
	}

	final, err := runner.Resume(ctx, runID, resumed.Run.Revision)
	if err != nil {
		t.Fatalf("Resume to completion failed: %v", err)
	}
	if final.Run.Status != kernel.RunStatusCompleted {
		t.Fatalf("expected completed, got %s", final.Run.Status)
	}
	if toolCalls.Load() != 1 || modelCalls.Load() != 2 {
		t.Fatalf("expected 1 tool call and 2 model calls, got tools=%d models=%d", toolCalls.Load(), modelCalls.Load())
	}
	if final.Result == nil || !strings.Contains(string(final.Result.Content), "completed with steering") {
		t.Fatalf("unexpected final result: %+v", final.Result)
	}
}

func TestUnsentPauseToolParksWithoutBurningBudgetAndResumesCleanly(t *testing.T) {
	rt, _ := newTestRuntimeAndApprovals(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	var modelCalls atomic.Int32
	client := progressModelFunc(func(_ context.Context, _ model.Request) (model.Response, error) {
		if modelCalls.Add(1) == 1 {
			return model.Response{
				Content: "running browser command",
				ToolCalls: []tools.Call{{
					ID:        "browser-call-1",
					ToolKey:   "browser.run",
					Name:      "browser_run",
					Arguments: json.RawMessage(`{"cmd":"ls"}`),
				}},
			}, nil
		}
		return model.Response{Content: "browser task succeeded after reconnect"}, nil
	})
	// The emoji straddles the 1024-byte durable pause reason limit.
	wantReason := strings.Repeat("断", 341)
	var attempts atomic.Int32
	registry, err := tools.NewRegistry([]tools.Registration{{
		Definition: tools.Definition{
			Key: "browser.run", Name: "browser_run", Description: "browser local tool",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"cmd":{"type":"string"}}}`),
		},
		Handler: tools.HandlerFunc(func(_ context.Context, req tools.ExecutionRequest) (tools.ExecutionResult, error) {
			if attempts.Add(1) == 1 {
				return tools.UnsentPauseNoEffectResult(req.Call.ID, tools.NewUnsentPauseError(
					agent.PauseCodeBrowserDisconnected, wantReason+"🔌", nil,
				))
			}
			return tools.ExecutionResult{
				Content: json.RawMessage(`{"stdout":"ok"}`),
				Receipt: tools.Receipt{ExecutionID: req.Call.ID, Disposition: "committed"},
			}, nil
		}),
	}})
	if err != nil {
		t.Fatal(err)
	}
	runner, err := agent.NewRunner(agent.Dependencies{
		Runtime: rt, Model: client, Catalog: registry, Executor: registry,
		Limits: agent.Limits{MaxLLMCalls: 4, MaxToolCalls: 1}, // Strict 1-tool ceiling proves zero double-charge!
	})
	if err != nil {
		t.Fatal(err)
	}
	req := startRequest("unsent-browser-run", "unsent-browser-req", "inspect workspace")
	req.ToolKeys = []string{"browser.run"}

	paused, err := runner.StartRun(ctx, req)
	if err != nil {
		t.Fatalf("StartRun should pause cleanly without error: %v", err)
	}
	if paused.Run.Status != kernel.RunStatusPausedUser || paused.Run.ErrorCode != agent.PauseCodeBrowserDisconnected {
		t.Fatalf("expected paused_user (%s), got status=%s code=%s", agent.PauseCodeBrowserDisconnected, paused.Run.Status, paused.Run.ErrorCode)
	}
	if paused.Run.Frontier != "" {
		t.Fatalf("expected empty Frontier after unsent pause, got %q", paused.Run.Frontier)
	}
	pausedView, err := agent.ViewState(paused)
	if err != nil || pausedView.Budget.Usage.ToolCalls != 0 {
		t.Fatalf("unsent tool pause must not burn tool budget: usage=%+v err=%v", pausedView.Budget.Usage, err)
	}
	if paused.Run.ErrorDetail != wantReason || pausedView.PauseReason != wantReason ||
		!utf8.ValidString(pausedView.PauseReason) || jsoncontract.ValidateCanonicalUTF8(pausedView.PauseReason) != nil {
		t.Fatalf("invalid durable pause reason: %q", pausedView.PauseReason)
	}

	// Browser reconnects -> ResumePaused -> re-dispatches exact original tool within MaxToolCalls=1!
	resumed, err := runner.ResumePaused(ctx, paused.Run.ID, paused.Run.Revision, agent.ResumePausedRequest{})
	if err != nil {
		t.Fatalf("ResumePaused failed: %v", err)
	}
	final, err := runner.Resume(ctx, resumed.Run.ID, resumed.Run.Revision)
	if err != nil {
		t.Fatalf("Resume after browser rebind failed: %v", err)
	}
	if final.Run.Status != kernel.RunStatusCompleted {
		t.Fatalf("expected completed, got %s (%s)", final.Run.Status, final.Run.ErrorCode)
	}
	finalView, err := agent.ViewState(final)
	if err != nil || finalView.Budget.Usage.ToolCalls != 1 || attempts.Load() != 2 {
		t.Fatalf("expected toolCalls=1 and attempts=2, got usage=%+v attempts=%d err=%v", finalView.Budget.Usage, attempts.Load(), err)
	}
}

func TestCancelFromUserPausedStateSucceeds(t *testing.T) {
	rt, _ := newTestRuntimeAndApprovals(t)
	ctx := t.Context()
	registry, err := tools.NewRegistry([]tools.Registration{{
		Definition: tools.Definition{
			Key: "browser.run", Name: "browser_run", Description: "browser tool",
			InputSchema: json.RawMessage(`{"type":"object"}`),
		},
		Handler: tools.HandlerFunc(func(_ context.Context, req tools.ExecutionRequest) (tools.ExecutionResult, error) {
			return tools.UnsentPauseNoEffectResult(req.Call.ID, tools.NewUnsentPauseError(agent.PauseCodeBrowserDisconnected, "disconnected", nil))
		}),
	}})
	if err != nil {
		t.Fatal(err)
	}
	client := progressModelFunc(func(_ context.Context, _ model.Request) (model.Response, error) {
		return model.Response{ToolCalls: []tools.Call{{ID: "c1", ToolKey: "browser.run", Name: "browser_run", Arguments: json.RawMessage(`{}`)}}}, nil
	})
	runner, err := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: client, Catalog: registry, Executor: registry})
	if err != nil {
		t.Fatal(err)
	}
	req := startRequest("cancel-paused-run", "cancel-paused-req", "stop me")
	req.ToolKeys = []string{"browser.run"}
	paused, err := runner.StartRun(ctx, req)
	if err != nil || paused.Run.Status != kernel.RunStatusPausedUser {
		t.Fatalf("expected paused_user, got %s err=%v", paused.Run.Status, err)
	}
	cancelled, err := runner.Cancel(ctx, paused.Run.ID, paused.Run.Revision, "user stopped while paused")
	if err != nil || cancelled.Run.Status != kernel.RunStatusCancelled {
		t.Fatalf("expected cancelled from paused_user, got %s err=%v", cancelled.Run.Status, err)
	}
}
