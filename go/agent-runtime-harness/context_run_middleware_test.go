package harness

import (
	"context"
	"testing"
	"time"

	runtimecontext "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/context"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/handoff"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/plugin"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/runrelation"
)

type contextHydrationProbe struct{ boundedContextPorts }

func newContextHydrationProbe(store Store, relations ContextRunRelationSource) (contextHydrationProbe, error) {
	return contextHydrationProbe{boundedContextPorts{store: store, relations: relations}}, nil
}

// check only asserts the returned Context; it does not execute a Run.
func (p contextHydrationProbe) check(ctx context.Context, inv plugin.RunInvocation, assert func(context.Context) (kernel.Snapshot, error)) (kernel.Snapshot, error) {
	hydrated, _, err := p.Hydrate(ctx, inv)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	return assert(hydrated)
}

type contextRunRelationFixture map[string]runrelation.Relation

func TestDelegatedSpecialistResumeDoesNotRehydrateSupervisorContext(t *testing.T) {
	store, turn, _, root := contextRunMiddlewareFixture(t)
	delegation := handoff.Delegation{
		MaxModelOutputTokens: 128,
		ID:                   "researcher-delegation", MemberID: "researcher",
		ChildRunID: "specialist-child", Goal: "independent task", Status: handoff.StatusQueued,
	}
	input, inputHash, err := marshalInvocationValue(delegation)
	if err != nil {
		t.Fatal(err)
	}
	input, inputHash, err = sealChildRootInput(input, inputHash, root)
	if err != nil {
		t.Fatal(err)
	}
	id, err := AgentInvocationID(turn.ID, "parent-delegation", delegation.ID)
	if err != nil {
		t.Fatal(err)
	}
	child := root
	child.ID, child.ExecutionRefID, child.ParentItemID, child.Input = id, "specialist-child", "parent-delegation", input
	child.InputHash = inputHash
	if _, _, err = store.CreateInvocation(t.Context(), child); err != nil {
		t.Fatal(err)
	}
	middleware, err := newContextHydrationProbe(store, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = middleware.check(t.Context(), plugin.RunInvocation{Operation: plugin.RunResume, Kind: kernel.RunKind("agent"), RunID: child.ExecutionRefID}, func(ctx context.Context) (kernel.Snapshot, error) {
		if _, ok := CurrentContextCheckpoint(ctx); ok {
			t.Fatal("supervisor history leaked into specialist")
		}
		if _, ok := CurrentContextWindowBinding(ctx); ok {
			t.Fatal("specialist bound to supervisor context")
		}
		resolved, _, resolveErr := resolveContextTurnForRun(ctx, store, nil, child.ExecutionRefID)
		if resolveErr != nil || resolved.ID != turn.ID {
			t.Fatalf("artifact ownership lost: %+v %v", resolved, resolveErr)
		}
		return kernel.Snapshot{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

const (
	contextRunHostTurnKind = "conversation_turn"
	contextRunTestActorID  = "actor"
	contextRunTestTenantID = "tenant"
)

func (fixture contextRunRelationFixture) GetByChild(_ context.Context, childRunID string) (runrelation.Relation, error) {
	value, ok := fixture[childRunID]
	if !ok {
		return runrelation.Relation{}, runrelation.ErrNotFound
	}
	return value, nil
}

func TestContextRunMiddlewareRehydratesTopLevelAgentAsOwner(t *testing.T) {
	for _, operation := range []plugin.RunOperation{plugin.RunStart, plugin.RunResume, plugin.RunResolveApproval} {
		t.Run(string(operation), func(t *testing.T) {
			t.Parallel()
			store, turn, checkpoint, root := contextRunMiddlewareFixture(t)
			middleware, err := newContextHydrationProbe(store, nil)
			if err != nil {
				t.Fatal(err)
			}

			_, err = middleware.check(t.Context(), plugin.RunInvocation{
				Operation: operation, Kind: kernel.RunKind("agent"), RunID: root.ExecutionRefID,
			}, func(ctx context.Context) (kernel.Snapshot, error) {
				assertContextRunHydration(t, ctx, turn.ID, ContextWindowOwner, checkpoint)
				return kernel.Snapshot{}, nil
			})
			if err != nil {
				t.Fatalf("run middleware: %v", err)
			}
		})
	}
}

func TestContextRunMiddlewareRehydratesDescendantAgentReadOnly(t *testing.T) {
	store, turn, checkpoint, root := contextRunMiddlewareFixture(t)
	const childRunID = "agent-capability-child"
	middleware, err := newContextHydrationProbe(store, contextRunRelationFixture{
		childRunID: {
			ParentRunID: root.ExecutionRefID, ChildRunID: childRunID,
			Kind: runrelation.KindDelegation, OwnerNodeID: "child-1", CreatedAt: time.Now().UTC(),
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = middleware.check(t.Context(), plugin.RunInvocation{
		Operation: plugin.RunResume, Kind: kernel.RunKind("agent"), RunID: childRunID,
	}, func(ctx context.Context) (kernel.Snapshot, error) {
		assertContextRunHydration(t, ctx, turn.ID, ContextWindowReadOnly, checkpoint)
		return kernel.Snapshot{}, nil
	})
	if err != nil {
		t.Fatalf("run middleware: %v", err)
	}
}

func TestContextRunMiddlewareReplacesStaleProcessCheckpointWithDurableTurnHead(t *testing.T) {
	store, turn, checkpoint, root := contextRunMiddlewareFixture(t)
	manager := runtimecontext.NewManager(runtimecontext.Dependencies{})
	window := runtimecontext.CloneWindow(checkpoint.Window)
	window.Entries = append(window.Entries, runtimecontext.Entry{ID: "continuation", Message: model.Message{Role: model.RoleAssistant, Content: model.TextParts("durable continuation")}})
	next, err := manager.Rollover(t.Context(), runtimecontext.RolloverRequest{Previous: checkpoint, Window: window, Reason: "pressure"})
	if err != nil {
		t.Fatal(err)
	}
	turn, err = store.CommitContextCheckpoint(t.Context(), ContextCheckpointCommit{
		TurnID: turn.ID, ExpectedTurnRevision: turn.Revision,
		ExpectedTurnCheckpointID: checkpoint.ID, ExpectedHeadCheckpointID: checkpoint.ID,
		Checkpoint: next, UpdatedAt: turn.UpdatedAt.Add(time.Second),
	})
	if err != nil {
		t.Fatal(err)
	}
	middleware, err := newContextHydrationProbe(store, nil)
	if err != nil {
		t.Fatal(err)
	}
	stale := withContextWindowBinding(withContextCheckpoint(t.Context(), checkpoint), turn.ID, ContextWindowOwner)
	_, err = middleware.check(stale, plugin.RunInvocation{
		Operation: plugin.RunResume, Kind: kernel.RunKind("agent"), RunID: root.ExecutionRefID,
	}, func(ctx context.Context) (kernel.Snapshot, error) {
		assertContextRunHydration(t, ctx, turn.ID, ContextWindowOwner, next)
		return kernel.Snapshot{}, nil
	})
	if err != nil {
		t.Fatalf("run middleware: %v", err)
	}
}

func contextRunMiddlewareFixture(t *testing.T) (*MemoryStore, Turn, runtimecontext.Checkpoint, Invocation) {
	t.Helper()
	now := time.Date(2026, 8, 22, 12, 30, 0, 0, time.UTC)
	store := NewMemoryStore()
	manager := runtimecontext.NewManager(runtimecontext.Dependencies{})
	checkpoint, err := manager.Open(t.Context(), runtimecontext.OpenRequest{
		ScopeID: "session-context-resume", StaticFingerprint: runtimecontext.StaticFingerprint("stable"),
		SourcePath: []string{"message-context-resume"}, Instructions: "stable instructions",
		Entries: []runtimecontext.Entry{{
			ID: "entry-context-resume", SourceID: "message-context-resume", TurnID: "host-turn",
			Message: model.Message{Role: model.RoleUser, Content: model.TextParts("persist this context")},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	turn, fresh, err := store.CreateTurn(t.Context(), Turn{
		ID: "turn-context-resume", SessionID: checkpoint.ScopeID,
		HostTurn: HostRef{Kind: contextRunHostTurnKind, ID: "host-turn"}, ConfigSnapshotID: "config-context-resume",
		Status: TurnRunning, Revision: 1, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil || !fresh {
		t.Fatalf("create turn fresh=%v err=%v", fresh, err)
	}
	turn, err = store.CommitContextCheckpoint(t.Context(), ContextCheckpointCommit{
		TurnID: turn.ID, ExpectedTurnRevision: turn.Revision, Checkpoint: checkpoint, UpdatedAt: now.Add(time.Second),
	})
	if err != nil {
		t.Fatalf("commit checkpoint: %v", err)
	}
	root, err := newAgentInvocation(
		turn.ID, "context-resume-request", "resume root",
		kernel.ActorRef{TenantID: contextRunTestTenantID, ActorID: contextRunTestActorID},
		kernel.ThreadRef{Kind: "conversation", ID: "thread"}, nil, nil, nil, now.Add(2*time.Second),
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = store.CreateInvocation(t.Context(), root); err != nil {
		t.Fatal(err)
	}
	return store, turn, checkpoint, root
}

func assertContextRunHydration(
	t *testing.T,
	ctx context.Context,
	turnID string,
	access ContextWindowAccess,
	checkpoint runtimecontext.Checkpoint,
) {
	t.Helper()
	binding, ok := CurrentContextWindowBinding(ctx)
	if !ok || binding.TurnID != turnID || binding.Access != access {
		t.Fatalf("binding = %#v, ok=%v", binding, ok)
	}
	got, ok := CurrentContextCheckpoint(ctx)
	if !ok || !sameContextCheckpointRef(got, contextCheckpointRef(checkpoint)) {
		t.Fatalf("checkpoint = %#v, ok=%v", got, ok)
	}
}
