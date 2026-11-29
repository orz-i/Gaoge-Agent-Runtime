package handoff_test

import (
	"context"
	"errors"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/handoff"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

func verifiedHandoffParent() kernel.Snapshot {
	return kernel.Snapshot{Run: kernel.Run{
		ID: "parent", Actor: kernel.ActorRef{TenantID: "tenant-A", ActorID: "actor-A"},
		Thread: kernel.ThreadRef{Kind: "conversation", ID: "thread-A"},
	}}
}

func persistHandoffParent(t *testing.T, rt *kernel.Runtime, parent kernel.Snapshot) kernel.Snapshot {
	t.Helper()
	created, err := rt.Create(t.Context(), kernel.CreateRequest{
		ID: parent.Run.ID, Kind: "handoff.test_parent", Actor: parent.Run.Actor,
		Thread: parent.Run.Thread, Goal: "coordinate", State: []byte("{}"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return created
}

// This adapter scripts the wire boundary. Its Kernel is real; the route still
// needs to verify every returned snapshot against the original delegation.
type remoteChildFixture struct {
	runtime *kernel.Runtime
	start   kernel.Snapshot
	load    kernel.Snapshot
	loadErr error
	starts  int
	loads   int
}

func (f *remoteChildFixture) RemoteRuntime() *kernel.Runtime { return f.runtime }
func (f *remoteChildFixture) MatchesRemoteDelegation(d handoff.Delegation) bool {
	return d.MemberID == "remote" && d.MemberRevision == "r1"
}
func (f *remoteChildFixture) ObservesFrozenRemoteShadow(rt *kernel.Runtime, _ handoff.Delegation, _ kernel.Snapshot) bool {
	return rt == f.runtime
}
func (f *remoteChildFixture) StartRun(context.Context, agent.StartRequest) (kernel.Snapshot, error) {
	f.starts++
	return f.start, nil
}
func (f *remoteChildFixture) LoadRun(context.Context, string) (kernel.Snapshot, error) {
	f.loads++
	return f.load, f.loadErr
}
func (*remoteChildFixture) CancelRemote(context.Context, string, uint64) (kernel.Snapshot, error) {
	panic("cancellation is outside the scripted start and read boundary")
}

func remoteHandoff() handoff.Delegation {
	return handoff.Delegation{ID: "delegate", MemberID: "remote", MemberRevision: "r1",
		Remote: true, ChildRunID: "child", Goal: "inspect", Status: handoff.StatusQueued}
}

func remoteHandoffChild(parent kernel.Run, d handoff.Delegation) kernel.Snapshot {
	return kernel.Snapshot{Run: kernel.Run{
		ID: d.ChildRunID, Kind: handoff.RemoteAgentRunKind, Actor: parent.Actor, Thread: parent.Thread,
		Goal: d.Goal, RequestID: parent.ID + ":" + d.ID, LogicalParentRunID: parent.ID,
		Status: kernel.RunStatusCompleted, Revision: 1,
	}, Result: &kernel.Result{ContentType: "application/json", Content: []byte(`{"answer":"correct"}`)}}
}

func TestHandoffRejectsUnverifiedRemoteSnapshots(t *testing.T) {
	t.Parallel()
	parent, d := verifiedHandoffParent(), remoteHandoff()
	cases := []struct {
		name   string
		change func(*kernel.Run)
	}{
		{"other ID", func(r *kernel.Run) { r.ID = "other" }},
		{"empty ID", func(r *kernel.Run) { r.ID = "" }},
		{"unknown status", func(r *kernel.Run) { r.Status = "unknown" }},
		{"foreign tenant", func(r *kernel.Run) { r.Actor.TenantID = "foreign" }},
		{"foreign actor", func(r *kernel.Run) { r.Actor.ActorID = "foreign" }},
		{"missing tenant", func(r *kernel.Run) { r.Actor.TenantID = "" }},
		{"foreign thread kind", func(r *kernel.Run) { r.Thread.Kind = "foreign" }},
		{"foreign thread ID", func(r *kernel.Run) { r.Thread.ID = "foreign" }},
		{"foreign goal", func(r *kernel.Run) { r.Goal = "other task" }},
		{"foreign request", func(r *kernel.Run) { r.RequestID = "other-parent:other-delegation" }},
		{"blank goal", func(r *kernel.Run) { r.Goal = "" }},
		{"blank request", func(r *kernel.Run) { r.RequestID = "" }},
		{"foreign logical parent", func(r *kernel.Run) { r.LogicalParentRunID = "foreign" }},
	}
	for _, kind := range []kernel.RunKind{"", agent.RunKind, "workflow", "team", "group_chat", "unrecognized"} {
		cases = append(cases, struct {
			name   string
			change func(*kernel.Run)
		}{"wrong kind " + string(kind), func(r *kernel.Run) { r.Kind = kind }})
	}
	for _, tc := range cases {
		for _, source := range []string{"load", "start", "refresh"} {
			t.Run(tc.name+"/"+source, func(t *testing.T) {
				rt, _, _ := deferredFixture(t, nil)
				child := remoteHandoffChild(parent.Run, d)
				tc.change(&child.Run)
				wire := &remoteChildFixture{runtime: rt, start: child, load: child}
				wantStarts := 0
				if source == "start" {
					wire.loadErr = kernel.ErrNotFound
					wantStarts = 1
				}
				c, err := handoff.New(handoff.Config{Remote: handoff.ChildRunnerResolverFunc(func(context.Context, handoff.Delegation) (handoff.ChildRunner, error) {
					return wire, nil
				})})
				if err != nil {
					t.Fatal(err)
				}
				var got handoff.Delegation
				if source == "refresh" {
					got, err = c.Refresh(t.Context(), parent, d)
				} else {
					got, err = c.StartOrLoad(t.Context(), parent, d)
				}
				if !errors.Is(err, handoff.ErrChildRunUnverified) || got.ID != "" || got.ChildRunID != "" ||
					len(got.Result) != 0 || wire.loads != 1 || wire.starts != wantStarts {
					t.Fatalf("foreign result escaped: %+v, err=%v, loads=%d, starts=%d", got, err, wire.loads, wire.starts)
				}
			})
		}
	}
}

func TestHandoffRefreshRequiresParentOrigin(t *testing.T) {
	rt, _, _ := deferredFixture(t, nil)
	parent, d := persistHandoffParent(t, rt, verifiedHandoffParent()), remoteHandoff()
	child := remoteHandoffChild(parent.Run, d)
	if _, err := rt.Create(t.Context(), kernel.CreateRequest{
		ID: child.Run.ID, Kind: child.Run.Kind, Actor: child.Run.Actor, Thread: child.Run.Thread,
		Goal: child.Run.Goal, RequestID: child.Run.RequestID, LogicalParentRunID: child.Run.LogicalParentRunID,
		State: []byte(`{}`),
	}); err != nil {
		t.Fatal(err)
	}
	wire := &remoteChildFixture{runtime: rt, load: child}
	c, err := handoff.New(handoff.Config{Remote: handoff.ChildRunnerResolverFunc(func(context.Context, handoff.Delegation) (handoff.ChildRunner, error) {
		return wire, nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Refresh(t.Context(), parent, d)
	if err != nil || got.Status != handoff.StatusCompleted || string(got.Result) != string(child.Result.Content) {
		t.Fatalf("original remote result unavailable: %+v %v", got, err)
	}
	foreign := parent
	foreign.Run.Actor.ActorID = "foreign"
	if got, err = c.Refresh(t.Context(), foreign, d); !errors.Is(err, handoff.ErrChildRunUnverified) ||
		len(got.Result) != 0 || wire.loads != 1 || wire.starts != 0 {
		t.Fatalf("unverified persisted child reached the protocol: %+v %v, loads=%d, starts=%d", got, err, wire.loads, wire.starts)
	}
	if _, err = c.Refresh(t.Context(), kernel.Snapshot{}, d); !errors.Is(err, handoff.ErrInvalidDelegation) {
		t.Fatalf("missing parent authorized refresh: %v", err)
	}
}
