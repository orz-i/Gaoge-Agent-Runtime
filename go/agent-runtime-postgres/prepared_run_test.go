package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
)

type preparedFixtureModel struct{}

func (preparedFixtureModel) Generate(context.Context, model.Request) (model.Response, error) {
	return model.Response{Content: "completed"}, nil
}

func TestSQLPreparedRunCanCancelAfterUndispatchedLeaseExpires(t *testing.T) {
	db := openKernelStoreTestDB(t)
	rt, err := kernel.New(kernel.Dependencies{Store: NewKernelStore(db)})
	if err != nil {
		t.Fatal(err)
	}
	r, err := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: preparedFixtureModel{}})
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := r.PrepareRun(t.Context(), agent.StartRequest{MaxModelOutputTokens: 128, ID: "expired-prepared", Actor: kernel.ActorRef{TenantID: "t", ActorID: "a"}, Thread: kernel.ThreadRef{Kind: "test", ID: "thread"}, RequestID: "start", Goal: "prepare"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = rt.AcquireExecution(t.Context(), kernel.ExecutionAcquireRequest{RunID: prepared.Run.ID, OwnerID: "crashed-before-physical", LeaseDuration: time.Minute}); err != nil {
		t.Fatal(err)
	}
	if _, err = r.Resume(t.Context(), prepared.Run.ID, prepared.Run.Revision); !errors.Is(err, kernel.ErrExecutionConflict) {
		t.Fatalf("live owner was ignored: %v", err)
	}
	if err = db.Table("agent_kernel_runs").Where("run_id = ?", prepared.Run.ID).UpdateColumn("execution_expires_at", time.Now().UTC().Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	cancelled, err := r.Cancel(t.Context(), prepared.Run.ID, prepared.Run.Revision, "stop")
	if err != nil || cancelled.Run.Status != kernel.RunStatusCancelled || cancelled.Run.Frontier != "" {
		t.Fatalf("undispatched Run did not cancel after lease expiry: %+v %v", cancelled.Run, err)
	}
}

func TestSQLPreparedRootControlUsesOriginalOperationFacts(t *testing.T) {
	db := openKernelStoreTestDB(t)
	rt, err := kernel.New(kernel.Dependencies{Store: NewKernelStore(db)})
	if err != nil {
		t.Fatal(err)
	}
	r, err := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: preparedFixtureModel{}})
	if err != nil {
		t.Fatal(err)
	}
	start := func(id string) kernel.Snapshot {
		t.Helper()
		s, e := r.PrepareRun(t.Context(), agent.StartRequest{
			MaxModelOutputTokens: 128,
			ID:                   id, RequestID: "source-" + id,
			Actor:  kernel.ActorRef{TenantID: "tenant", ActorID: "actor"},
			Thread: kernel.ThreadRef{Kind: "conversation", ID: "thread"},
			Goal:   "original", Model: "model",
		})
		if e != nil || s.Run.Status != kernel.RunStatusRunning {
			t.Fatalf("Prepare Root: %+v %v", s.Run, e)
		}
		if s.Run.Frontier != "" {
			t.Fatalf("prepare admitted an operation: %q", s.Run.Frontier)
		}
		return s
	}
	original := start("original-prepared")
	cancelled, err := rt.Cancel(t.Context(), original.Run.ID, original.Run.Revision, "before Model")
	if err != nil || cancelled.Run.Status != kernel.RunStatusCancelled {
		t.Fatalf("native pre-dispatch Cancel: %+v %v", cancelled.Run, err)
	}
	view, err := agent.ViewState(cancelled)
	if err != nil || len(view.ModelInvocations) != 0 {
		t.Fatalf("pre-dispatch Cancel invented a Model operation: %+v %v", view.ModelInvocations, err)
	}
	next := start("next-prepared")
	terminal, err := r.Resume(t.Context(), next.Run.ID, next.Run.Revision)
	if err != nil || terminal.Run.Status != kernel.RunStatusCompleted {
		t.Fatalf("Resume Model operation: %+v %v", terminal.Run, err)
	}
	view, err = agent.ViewState(terminal)
	if err != nil || len(view.ModelInvocations) != 1 {
		t.Fatalf("completed Run lost original Model invocation: %+v %v", view.ModelInvocations, err)
	}
	effect, err := rt.LoadEffect(t.Context(), view.ModelInvocations[0].ID)
	if err != nil || effect.Phase != kernel.EffectConsumed || len(effect.Outcome) == 0 || effect.RunID != next.Run.ID {
		t.Fatalf("completed Run lost original Model receipt: %+v %v", effect, err)
	}
}
