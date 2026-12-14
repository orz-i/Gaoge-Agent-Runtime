package agent

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	runtimebudget "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/observability"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/plugin"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

func (runner *Runner) publishRunEvent(ctx context.Context, snapshot kernel.Snapshot, eventType string, terminal bool) {
	runner.publish(ctx, snapshot.Run.ID, plugin.Event{
		Type: eventType, Message: snapshot.Run.ErrorDetail, Revision: snapshot.Run.Revision,
		Status: string(snapshot.Run.Status), Terminal: terminal,
	})
	runner.recordRunTelemetry(ctx, snapshot, eventType)
}

// Keep the established executor receipt fields and attach frozen call
// identity for correlating public started/completed phases. HTTP projects
// this metadata through a separate allowlist before it leaves the server.
type toolFeedCompletion struct {
	tools.Receipt
	CallID  string `json:"callID,omitempty"`
	ToolKey string `json:"toolKey,omitempty"`
}

func publicToolCompletionReceipt(state runState, receipt tools.Receipt) toolFeedCompletion {
	value := toolFeedCompletion{Receipt: receipt}
	for i := len(state.Messages) - 1; i >= 0; i-- {
		message := state.Messages[i]
		if message.Role != model.RoleTool {
			continue
		}
		value.CallID = message.ToolCallID
		value.ToolKey = toolCallKeysByID(state.Messages)[value.CallID]
		break
	}
	return value
}

func (runner *Runner) publishToolEvent(
	ctx context.Context, snapshot kernel.Snapshot, eventType string, value interface{},
) {
	runner.publishValue(ctx, snapshot.Run.ID, plugin.Event{
		Type: eventType, Revision: snapshot.Run.Revision, Status: string(snapshot.Run.Status),
	}, value)
}

func (runner *Runner) publishValue(ctx context.Context, runID string, event plugin.Event, value interface{}) {
	data, err := json.Marshal(value)
	if err != nil {
		return
	}
	event.Data = data
	runner.publish(ctx, runID, event)
}

func (runner *Runner) publish(ctx context.Context, runID string, event plugin.Event) {
	if runner == nil || runner.observers == nil {
		return
	}
	event.RunID = strings.TrimSpace(runID)
	event.RunKind = RunKind
	publishContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	runner.observers.Observe(publishContext, event)
}

func (runner *Runner) recordRunTelemetry(ctx context.Context, snapshot kernel.Snapshot, eventType string) {
	phase := observability.Phase("")
	switch eventType {
	case EventRunStarted:
		phase = observability.PhaseStarted
	case EventRunCompleted:
		phase = observability.PhaseCompleted
	case EventRunFailed:
		phase = observability.PhaseFailed
	default:
		return
	}
	usage := runtimebudget.Usage{}
	if view, err := ViewState(snapshot); err == nil {
		usage = view.Budget.Usage
	}
	duration := time.Duration(0)
	if phase != observability.PhaseStarted && !snapshot.Run.CreatedAt.IsZero() && !snapshot.Run.UpdatedAt.Before(snapshot.Run.CreatedAt) {
		duration = snapshot.Run.UpdatedAt.Sub(snapshot.Run.CreatedAt)
	}
	runner.recordTelemetry(ctx, observability.Event{
		Scope: observability.ScopeRun, Phase: phase, RunID: snapshot.Run.ID, RunKind: RunKind,
		Revision: snapshot.Run.Revision, Status: string(snapshot.Run.Status), ErrorCode: snapshot.Run.ErrorCode,
		ObservedAt: runner.clock.Now().UTC(), Duration: duration, Usage: usage,
	})
}

func (runner *Runner) finishModelTelemetry(ctx context.Context, event observability.Event, run kernel.Run,
	phase observability.Phase, code string, receipt *model.Response,
) {
	endedAt := runner.clock.Now().UTC()
	event.Phase, event.ErrorCode = phase, code
	event.RunID, event.Revision, event.Status = run.ID, run.Revision, string(run.Status)
	event.Duration, event.ObservedAt = endedAt.Sub(event.ObservedAt), endedAt
	if receipt != nil {
		event.ResponseID, event.Usage = receipt.ResponseID, telemetryModelUsage(receipt.Usage)
	}
	runner.recordTelemetry(ctx, event)
}

func (runner *Runner) recordTelemetry(ctx context.Context, event observability.Event) {
	if runner == nil || runner.telemetry == nil {
		return
	}
	if event.ObservedAt.IsZero() {
		event.ObservedAt = runner.clock.Now().UTC()
	}
	recordContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	runner.telemetry.Record(recordContext, event)
}
