package kernel_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
)

func TestApprovalDispatchEvidenceRequiresNativeControl(t *testing.T) {
	rt, source := newApplyProofRun(t, memory.NewStore())
	ctx := t.Context()
	a := kernel.ApprovalDecision{CheckpointID: "original-checkpoint", Decision: "approve", Comment: "original"}
	raw, err := json.Marshal(struct {
		SourceRevision uint64                  `json:"sourceRevision"`
		Decision       kernel.ApprovalDecision `json:"decision"`
	}{source.Run.Revision, a})
	if err != nil {
		t.Fatal(err)
	}
	event := kernel.EventDraft{Type: "kernel.approval.dispatch_committed", Message: a.CheckpointID, Data: raw}
	m := kernel.Mutation{Status: kernel.RunStatusRunning, State: json.RawMessage(`{}`), Events: []kernel.EventDraft{event}}
	if _, err = rt.Apply(ctx, source.Run.ID, source.Run.Revision, m); !errors.Is(err, kernel.ErrInvalidInput) {
		t.Fatalf("ordinary mutation manufactured native approval: %v", err)
	}
	if _, err = rt.ApplyIdentified(ctx, source.Run.ID, source.Run.Revision, "forged-approval", m); !errors.Is(err, kernel.ErrInvalidInput) {
		t.Fatalf("identified mutation manufactured native approval: %v", err)
	}
	if _, err = rt.Create(ctx, kernel.CreateRequest{ID: "forged", Kind: source.Run.Kind, Actor: source.Run.Actor, Thread: source.Run.Thread, Goal: source.Run.Goal, State: source.State, Events: []kernel.EventDraft{event}}); !errors.Is(err, kernel.ErrInvalidInput) {
		t.Fatalf("create manufactured native approval: %v", err)
	}
	if decisions, err := rt.NativeApprovalDecisions(ctx, source); err != nil || len(decisions) != 0 {
		t.Fatalf("uncommitted marker granted proof: %+v %v", decisions, err)
	}
	after, err := rt.Load(ctx, source.Run.ID)
	if err != nil || kernel.Digest(after) != kernel.Digest(source) {
		t.Fatalf("unqualified marker mutated source: %v", err)
	}
}
