package agent_test

import (
	"context"
	"errors"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
)

type childStartInputProbe struct{ calls int }

func (*childStartInputProbe) BindingID() string { return "root-inputs" }

func (source *childStartInputProbe) ReadRunInputs(context.Context, kernel.Run, uint64, int) ([]agent.RunInput, error) {
	source.calls++
	return nil, nil
}

func TestChildStartUsesLiveNativeParentAndIsolatedInputs(t *testing.T) {
	for _, mode := range []string{"missing-origin", "foreign-actor", "terminal-parent", "live-parent"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			rt, err := kernel.New(kernel.Dependencies{Store: memory.NewStore()})
			if err != nil {
				t.Fatal(err)
			}
			actor := kernel.ActorRef{TenantID: "tenant", ActorID: "actor"}
			thread := kernel.ThreadRef{Kind: "conversation", ID: "thread"}
			parent, err := rt.Create(ctx, kernel.CreateRequest{
				ID: "root", Kind: "workflow", Actor: actor, Thread: thread, Goal: "original", State: []byte(`{}`),
			})
			if err != nil {
				t.Fatal(err)
			}
			inputs, model := &childStartInputProbe{}, &nativeLeaseFixtureModel{}
			runner, err := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: model, Inputs: inputs})
			if err != nil {
				t.Fatal(err)
			}
			origin := []byte(`{"isolatedContext":true}`)
			request := agent.StartRequest{
				MaxModelOutputTokens: 128,
				ID:                   "child", LogicalParentRunID: parent.Run.ID, RequestID: "source", Goal: "new model call",
				OriginFingerprint: agent.FrozenOriginFingerprint(origin), Actor: actor, Thread: thread, Model: "model",
			}
			var expected error
			switch mode {
			case "missing-origin":
				request.OriginFingerprint, expected = "", agent.ErrInvalidRequest
			case "foreign-actor":
				request.Actor.ActorID, expected = "other", kernel.ErrExecutionConflict
			case "terminal-parent":
				if _, err = rt.Cancel(ctx, parent.Run.ID, parent.Run.Revision, "original cancellation"); err != nil {
					t.Fatal(err)
				}
				expected = kernel.ErrExecutionConflict
			}
			started, err := runner.StartRun(ctx, request)
			if expected != nil {
				if !errors.Is(err, expected) || inputs.calls != 0 || model.calls != 0 {
					t.Fatalf("denied child read inputs or entered the provider: err=%v inputs=%d models=%d", err, inputs.calls, model.calls)
				}
				if _, loadErr := rt.Load(ctx, request.ID); !errors.Is(loadErr, kernel.ErrNotFound) {
					t.Fatalf("denied child persisted a Run: %v", loadErr)
				}
				return
			}
			view, viewErr := agent.ViewState(started)
			if err != nil || viewErr != nil || started.Run.Status != kernel.RunStatusCompleted || started.Run.LogicalParentRunID != parent.Run.ID ||
				!agent.MatchesFrozenOrigin(started, origin) || view.InputBinding != "" || inputs.calls != 0 || model.calls != 1 {
				t.Fatalf("child did not preserve its frozen origin and isolated input binding: %+v %v %v", started.Run, err, viewErr)
			}
		})
	}
}
