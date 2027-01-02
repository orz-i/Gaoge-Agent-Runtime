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
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/runrelation"
)

func TestRemovedCompositeKindCannotRunAgentLoop(t *testing.T) {
	for _, name := range []string{"team", "group_chat", "workflow"} {
		t.Run(name, func(t *testing.T) {
			rt, err := kernel.New(kernel.Dependencies{Store: memory.NewStore()})
			if err != nil {
				t.Fatal(err)
			}
			loop, err := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: expiryNativeModel(func(context.Context, model.Request) (model.Response, error) {
				t.Error("unsupported Run kind entered Agent Model dispatch")
				return model.Response{}, errors.New("unexpected Model call")
			})})
			if err != nil {
				t.Fatal(err)
			}
			req := agent.StartRequest{
				MaxModelOutputTokens: 128, ID: "original-agent", Goal: "prepare Agent state",
				Actor:  kernel.ActorRef{TenantID: "t", ActorID: "a"},
				Thread: kernel.ThreadRef{Kind: "conversation", ID: "thread"}}
			prepared, err := loop.PrepareRun(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			snap, err := rt.Create(t.Context(), kernel.CreateRequest{
				ID: "obsolete-run", Kind: kernel.RunKind(name),
				Actor: req.Actor, Thread: req.Thread,
				Goal: "unsupported", State: prepared.State,
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := loop.Resume(t.Context(), snap.Run.ID, snap.Run.Revision); !errors.Is(err, agent.ErrInvalidRequest) {
				t.Fatalf("unsupported kind %s entered Agent Loop: %v", name, err)
			}
			if current, err := rt.Load(t.Context(), snap.Run.ID); err != nil || current.Run.Revision != snap.Run.Revision || current.Run.Frontier != "" {
				t.Fatalf("unsupported Run changed: %+v %v", current.Run, err)
			}
		})
	}
}

func TestRemovedCompositeRelationKindsAreRejected(t *testing.T) {
	for _, name := range []runrelation.Kind{"team_member", "group_chat_speaker", "workflow_effect"} {
		_, err := runrelation.Prepare(runrelation.Relation{
			ParentRunID: "parent", ChildRunID: "child", Kind: name, OwnerNodeID: "owner",
			CreatedAt: time.Now().UTC(),
		})
		if !errors.Is(err, runrelation.ErrInvalidInput) {
			t.Fatalf("removed relation %s accepted: %v", name, err)
		}
	}
}
