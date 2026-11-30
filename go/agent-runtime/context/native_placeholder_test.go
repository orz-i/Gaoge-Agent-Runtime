package context_test

import (
	"errors"
	"testing"

	runtimectx "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/context"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
)

func TestRolloverPreservesEmptyAssistantNativeContinuationAcrossRestart(t *testing.T) {
	manager := runtimectx.NewManager(runtimectx.Dependencies{})
	checkpoint, err := manager.Open(t.Context(), openRequest("native-user"))
	requireNoError(t, err)
	window := runtimectx.CloneWindow(checkpoint.Window)
	window.Entries = append(window.Entries, runtimectx.Entry{ID: "placeholder", Message: model.Message{Role: model.RoleAssistant}})
	captured, err := manager.Rollover(t.Context(), runtimectx.RolloverRequest{Previous: checkpoint, Window: window, Reason: "pressure"})
	requireNoError(t, err)
	if !runtimectx.ValidCheckpoint(captured) {
		t.Fatal("native continuation placeholder corrupted the checkpoint")
	}
	restarted := runtimectx.NewManager(runtimectx.Dependencies{})
	finalWindow := runtimectx.CloneWindow(captured.Window)
	finalWindow.Entries = append(finalWindow.Entries, runtimectx.Entry{ID: "finished", Message: model.Message{Role: model.RoleAssistant, Content: model.TextParts("finished using native evidence")}})
	_, err = restarted.Rollover(t.Context(), runtimectx.RolloverRequest{Previous: captured, Window: finalWindow, Reason: "pressure"})
	requireNoError(t, err)
	window.Entries[len(window.Entries)-1].Message.ToolCallID = "unmatched-result"
	_, err = manager.Rollover(t.Context(), runtimectx.RolloverRequest{Previous: checkpoint, Window: window, Reason: "pressure"})
	if !errors.Is(err, runtimectx.ErrLineageConflict) {
		t.Fatalf("assistant placeholder authorized an unmatched tool result: %v", err)
	}
}
