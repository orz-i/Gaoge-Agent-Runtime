package conformance

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

func runGenericKernelResume(t *testing.T, factory ExecutionStoreFactory) {
	request := kernel.CreateRequest{
		ID: "generic-gate", Kind: "test.feature", Goal: "wait on a feature gate",
		Actor:  kernel.ActorRef{TenantID: "tenant", ActorID: "actor"},
		Thread: kernel.ThreadRef{Kind: "conversation", ID: "thread"},
		State:  json.RawMessage(`{"step":0}`),
	}
	resume := kernel.Mutation{Status: kernel.RunStatusRunning, State: json.RawMessage(`{"step":1}`)}
	for _, status := range []kernel.RunStatus{kernel.RunStatusWaitingInput, kernel.RunStatusPausedBudget} {
		t.Run(string(status), func(t *testing.T) {
			ctx := t.Context()
			rt, err := kernel.New(kernel.Dependencies{Store: factory(t)})
			if err != nil {
				t.Fatal(err)
			}
			created, err := rt.Create(ctx, request)
			if err != nil {
				t.Fatal(err)
			}
			park := kernel.Mutation{Status: status, State: created.State}
			if status == kernel.RunStatusWaitingInput {
				park.Checkpoint = &kernel.Checkpoint{ID: "external-wait", Kind: "test.feature", Status: kernel.CheckpointPending,
					Payload: json.RawMessage(`{"request":"answer"}`), CreatedAt: rt.Now()}
			}
			waiting, err := rt.Apply(ctx, request.ID, created.Run.Revision, park)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := rt.Apply(ctx, request.ID, waiting.Run.Revision, kernel.Mutation{
				Status: kernel.RunStatusFailed, State: waiting.State, ErrorCode: "test.failed",
			}); !errors.Is(err, kernel.ErrExecutionRequired) {
				t.Fatalf("plain Apply could terminalize a parked Run: %v", err)
			}
			running, err := rt.Apply(ctx, request.ID, waiting.Run.Revision, resume)
			if err != nil || running.Run.Status != kernel.RunStatusRunning || running.Run.Revision != waiting.Run.Revision+1 ||
				string(running.State) != string(resume.State) || running.Checkpoint != nil {
				t.Fatalf("unclaimed Run did not resume: %+v %v", running, err)
			}
			if _, err := rt.Apply(ctx, request.ID, waiting.Run.Revision, resume); !errors.Is(err, kernel.ErrConflict) {
				t.Fatalf("stale resume changed Run: %v", err)
			}
		})
	}
	t.Run("lease", func(t *testing.T) {
		ctx := t.Context()
		rt, err := kernel.New(kernel.Dependencies{Store: factory(t)})
		if err != nil {
			t.Fatal(err)
		}
		fenced := request
		fenced.ExecutionRequired = true
		created, err := rt.Create(ctx, fenced)
		if err != nil {
			t.Fatal(err)
		}
		lease, err := rt.AcquireExecution(ctx, kernel.ExecutionAcquireRequest{RunID: request.ID, OwnerID: "owner", LeaseDuration: time.Minute})
		if err != nil {
			t.Fatal(err)
		}
		bound, err := rt.WithExecution(lease)
		if err != nil {
			t.Fatal(err)
		}
		paused, err := bound.Apply(ctx, request.ID, created.Run.Revision, kernel.Mutation{Status: kernel.RunStatusPausedBudget, State: created.State})
		if err != nil {
			t.Fatal(err)
		}
		for _, caller := range []*kernel.Runtime{rt, bound} {
			if _, err := caller.Apply(ctx, request.ID, paused.Run.Revision, resume); !errors.Is(err, kernel.ErrExecutionRequired) {
				t.Fatalf("plain Apply crossed an execution guard: %v", err)
			}
		}
	})
	for _, kind := range []kernel.RunKind{"agent", "agent.remote"} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			store := factory(t)
			rt, err := kernel.New(kernel.Dependencies{Store: store})
			if err != nil {
				t.Fatal(err)
			}
			// Seed a parked native snapshot to exercise the Store's resume fence.
			parked, err := store.Create(ctx, kernel.Record{Run: kernel.Run{
				ID: request.ID, Kind: kind, Goal: request.Goal, Actor: request.Actor, Thread: request.Thread,
				Status: kernel.RunStatusPausedBudget, Revision: 1, CreatedAt: rt.Now(), UpdatedAt: rt.Now(),
			}, State: request.State}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := rt.Apply(ctx, request.ID, parked.Run.Revision, resume); !errors.Is(err, kernel.ErrExecutionRequired) {
				t.Fatalf("plain Apply crossed the native %s guard: %v", kind, err)
			}
		})
	}
}
