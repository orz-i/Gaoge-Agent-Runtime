package memory_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
)

type settlementLeaseClock struct{ now time.Time }

func (c *settlementLeaseClock) Now() time.Time { return c.now }

type settlementLeaseModel struct{}

func (settlementLeaseModel) Generate(context.Context, model.Request) (model.Response, error) {
	return model.Response{Content: "done"}, nil
}

func TestPreparedRunCanCancelAfterUndispatchedLeaseExpires(t *testing.T) {
	clock := &settlementLeaseClock{now: time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC)}
	store := memory.NewStoreWithExecutionClock(clock)
	rt, err := kernel.New(kernel.Dependencies{Store: store})
	if err != nil {
		t.Fatal(err)
	}
	r, err := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: settlementLeaseModel{}})
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := r.PrepareRun(t.Context(), agent.StartRequest{MaxModelOutputTokens: 128, ID: "prepared", Actor: kernel.ActorRef{TenantID: "t", ActorID: "a"}, Thread: kernel.ThreadRef{Kind: "test", ID: "thread"}, RequestID: "start", Goal: "prepare"})
	if err != nil {
		t.Fatal(err)
	}
	first, err := rt.AcquireExecution(t.Context(), kernel.ExecutionAcquireRequest{RunID: prepared.Run.ID, OwnerID: "crashed-before-admission", LeaseDuration: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.Resume(t.Context(), prepared.Run.ID, prepared.Run.Revision); !errors.Is(err, kernel.ErrExecutionConflict) {
		t.Fatalf("live lease was ignored: %v", err)
	}
	clock.now = clock.now.Add(2 * time.Minute)
	current, err := rt.Load(t.Context(), prepared.Run.ID)
	if err != nil || current.Run.Frontier != "" || current.Run.Revision != prepared.Run.Revision {
		t.Fatalf("undispatched Run acquired an Effect: %+v %v", current.Run, err)
	}
	cancelled, err := rt.Cancel(t.Context(), prepared.Run.ID, prepared.Run.Revision, "stop before admission")
	if err != nil || cancelled.Run.Status != kernel.RunStatusCancelled {
		t.Fatalf("expired computation blocked Cancel: %+v %v", cancelled.Run, err)
	}
	bound, err := rt.WithExecution(first)
	if err != nil {
		t.Fatal(err)
	}
	if err = bound.RequireExecution(t.Context(), prepared.Run.ID); err == nil {
		t.Fatal("cancelled Run accepted the original lease")
	}
}
