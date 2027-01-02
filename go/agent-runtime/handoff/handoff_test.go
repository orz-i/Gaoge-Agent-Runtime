package handoff_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/handoff"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

func TestNativeChildReusesStableIdentity(t *testing.T) {
	t.Parallel()
	rt, child, provider := deferredFixture(t, nil)
	c, err := handoff.New(handoff.Config{Local: child, PrepareLocal: true})
	if err != nil {
		t.Fatal(err)
	}
	parent := persistHandoffParent(t, rt, verifiedHandoffParent())
	d := handoff.Delegation{
		MaxModelOutputTokens: 128, ID: "delegate", MemberID: "local", NativeLocal: true,
		ChildRunID: "child", Goal: "research", Status: handoff.StatusQueued}
	frozen := []byte("{\"intent\":\"research\"}")
	first, err := c.StartNative(t.Context(), rt, child, parent, d, frozen)
	if err != nil || first.Run.ID != d.ChildRunID || first.Run.LogicalParentRunID != parent.Run.ID || provider.calls != 0 {
		t.Fatalf("prepare: %+v %v, calls=%d", first.Run, err, provider.calls)
	}
	if _, err = c.StartNative(t.Context(), rt, child, parent, d, frozen); !errors.Is(err, kernel.ErrAlreadyExists) {
		t.Fatalf("duplicate native Create bypassed original identity: %v", err)
	}
	second, err := rt.Load(t.Context(), d.ChildRunID)
	if err != nil || !reflect.DeepEqual(first, second) {
		t.Fatalf("duplicate changed original: %+v %v", second.Run, err)
	}
	pending, err := c.Refresh(t.Context(), parent, d)
	if !errors.Is(err, handoff.ErrChildPending) || pending.Status != handoff.StatusRunning {
		t.Fatalf("pending=%+v %v", pending, err)
	}
	if _, err := child.Resume(t.Context(), d.ChildRunID, first.Run.Revision); err != nil {
		t.Fatal(err)
	}
	done, err := c.Refresh(t.Context(), parent, d)
	if err != nil || done.Status != handoff.StatusCompleted || provider.calls != 1 {
		t.Fatalf("original child=%+v %v, calls=%d", done, err, provider.calls)
	}
}

func TestRoutedCoordinatorSelectsRemoteOnlyForRemoteDelegation(t *testing.T) {
	t.Parallel()
	rt, local, provider := deferredFixture(t, nil)
	parent, d := verifiedHandoffParent(), remoteHandoff()
	shadow := remoteHandoffChild(parent.Run, d)
	shadow.Run.Status, shadow.Result = kernel.RunStatusRunning, nil
	wire := &remoteChildFixture{runtime: rt, start: shadow, loadErr: kernel.ErrNotFound}
	c, err := handoff.New(handoff.Config{Local: local, Remote: handoff.ChildRunnerResolverFunc(func(_ context.Context, requested handoff.Delegation) (handoff.ChildRunner, error) {
		if !reflect.DeepEqual(requested, d) {
			t.Fatalf("foreign route selection: %+v", requested)
		}
		return wire, nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.StartOrLoad(t.Context(), parent, d)
	if !errors.Is(err, handoff.ErrChildPending) || got.Status != handoff.StatusRunning || wire.starts != 1 || provider.calls != 0 {
		t.Fatalf("wrong executor: %+v %v, remote=%d local=%d", got, err, wire.starts, provider.calls)
	}
}

func TestRoutedCoordinatorFailsClosedWithoutChild(t *testing.T) {
	t.Parallel()
	cause := errors.New("unknown route")
	c, err := handoff.New(handoff.Config{Remote: handoff.ChildRunnerResolverFunc(func(context.Context, handoff.Delegation) (handoff.ChildRunner, error) {
		return nil, cause
	})})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Refresh(t.Context(), verifiedHandoffParent(), remoteHandoff()); !errors.Is(err, handoff.ErrChildUnavailable) || !errors.Is(err, cause) {
		t.Fatalf("expected unavailable child, got %v", err)
	}
}

func TestResolveJoinAllCollectFailsWhenEveryDelegationFails(t *testing.T) {
	t.Parallel()
	delegations := []handoff.Delegation{
		{ID: "a", MemberID: "a", ChildRunID: "ra", Goal: "a", Status: handoff.StatusFailed},
		{ID: "b", MemberID: "b", ChildRunID: "rb", Goal: "b", Status: handoff.StatusCancelled},
	}
	join, err := handoff.ResolveJoin(handoff.Join{
		Mode: handoff.JoinAll, Quorum: 1, FailurePolicy: handoff.FailureCollect,
		Status: handoff.JoinPending,
	}, delegations)
	if !errors.Is(err, handoff.ErrJoinFailed) || join.Status != handoff.JoinFailed ||
		join.ErrorCode != "handoff.no_success" || join.Completed != 0 || join.Failed != 1 || join.Cancelled != 1 {
		t.Fatalf("unexpected all-failed collect join: %#v, %v", join, err)
	}
}

func TestResolveJoinAllCollectAllowsPartialSuccessAfterAllMembersSettle(t *testing.T) {
	t.Parallel()
	delegations := []handoff.Delegation{
		{ID: "a", MemberID: "a", ChildRunID: "ra", Goal: "a", Status: handoff.StatusCompleted},
		{ID: "b", MemberID: "b", ChildRunID: "rb", Goal: "b", Status: handoff.StatusFailed},
	}
	join, err := handoff.ResolveJoin(handoff.Join{
		Mode: handoff.JoinAll, Quorum: 1, FailurePolicy: handoff.FailureCollect,
		Status: handoff.JoinPending,
	}, delegations)
	if err != nil || join.Status != handoff.JoinReady || join.Completed != 1 || join.Failed != 1 ||
		len(join.ResultIDs) != 1 || join.ResultIDs[0] != "a" {
		t.Fatalf("unexpected partial-success collect join: %#v, %v", join, err)
	}
}

func TestResolveJoinPolicies(t *testing.T) {
	t.Parallel()
	delegations := []handoff.Delegation{
		{ID: "a", MemberID: "a", ChildRunID: "ra", Goal: "a", Status: handoff.StatusCompleted},
		{ID: "b", MemberID: "b", ChildRunID: "rb", Goal: "b", Status: handoff.StatusFailed},
		{ID: "c", MemberID: "c", ChildRunID: "rc", Goal: "c", Status: handoff.StatusRunning},
	}
	anyJoin, err := handoff.ResolveJoin(handoff.Join{
		Mode: handoff.JoinAny, Quorum: 1, FailurePolicy: handoff.FailureCollect,
		Status: handoff.JoinPending,
	}, delegations)
	if err != nil || anyJoin.Status != handoff.JoinReady || len(anyJoin.ResultIDs) != 1 {
		t.Fatalf("unexpected any join: %#v, %v", anyJoin, err)
	}
	failFast, err := handoff.ResolveJoin(handoff.Join{
		Mode: handoff.JoinAll, Quorum: 1, FailurePolicy: handoff.FailureFailFast,
		Status: handoff.JoinPending,
	}, delegations)
	if !errors.Is(err, handoff.ErrJoinFailed) || failFast.Status != handoff.JoinFailed {
		t.Fatalf("unexpected fail-fast join: %#v, %v", failFast, err)
	}
	quorum, err := handoff.ResolveJoin(handoff.Join{
		Mode: handoff.JoinQuorum, Quorum: 2, FailurePolicy: handoff.FailureCollect,
		Status: handoff.JoinPending,
	}, delegations)
	if !errors.Is(err, handoff.ErrJoinPending) || quorum.Status != handoff.JoinPending {
		t.Fatalf("unexpected quorum join: %#v, %v", quorum, err)
	}
}

type modelFunc func(context.Context, model.Request) (model.Response, error)

func (f modelFunc) Generate(ctx context.Context, request model.Request) (model.Response, error) {
	return f(ctx, request)
}

type unusedDiscovery struct{}

func (unusedDiscovery) Search(context.Context, agent.ToolDiscoveryRequest) ([]string, error) {
	panic("the Model completed without asking to discover Tools")
}

func TestHandoffForwardsOnlyAuthorizedChildInitialToolKeys(t *testing.T) {
	t.Parallel()
	const contextReadKey = "harness.read_context_artifact"
	keys := []string{contextReadKey}
	for i := 1; i < 16; i++ {
		keys = append(keys, fmt.Sprintf("mcp.search_docs_%d", i))
	}
	registrations := make([]tools.Registration, 0, len(keys))
	for i, key := range keys {
		registrations = append(registrations, tools.Registration{
			Definition: tools.Definition{Key: key, Name: fmt.Sprintf("tool_%d", i), InputSchema: json.RawMessage("{}")},
			Handler: tools.HandlerFunc(func(context.Context, tools.ExecutionRequest) (tools.ExecutionResult, error) {
				t.Fatal("an initial capability must not execute automatically")
				return tools.ExecutionResult{}, nil
			}),
		})
	}
	catalog, err := tools.NewRegistry(registrations)
	if err != nil {
		t.Fatal(err)
	}
	rt, _, _ := deferredFixture(t, nil)
	calls := 0
	provider := modelFunc(func(_ context.Context, request model.Request) (model.Response, error) {
		calls++
		var visible []string
		for _, item := range request.Tools {
			visible = append(visible, item.Key)
		}
		slices.Sort(visible)
		if !slices.Equal(visible, []string{agent.ToolDiscoveryKey, contextReadKey}) {
			t.Fatalf("initially visible Tools: %v", visible)
		}
		return model.Response{Content: "done"}, nil
	})
	child, err := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: provider, Catalog: catalog, Executor: catalog, ToolDiscovery: unusedDiscovery{}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := handoff.New(handoff.Config{Local: child})
	if err != nil {
		t.Fatal(err)
	}
	parent := persistHandoffParent(t, rt, verifiedHandoffParent())
	d := handoff.Delegation{
		MaxModelOutputTokens: 128, ID: "authorized-context", MemberID: "researcher", NativeLocal: true,
		ChildRunID: "child-context", Goal: "Summarize evidence", Status: handoff.StatusQueued,
		ToolKeys: keys, InitialToolKeys: []string{contextReadKey}}
	frozen := []byte("{}")
	got, err := c.StartNative(t.Context(), rt, child, parent, d, frozen)
	if err != nil || got.Run.Status != kernel.RunStatusCompleted || calls != 1 {
		t.Fatalf("child=%+v, err=%v, calls=%d", got.Run, err, calls)
	}
	view, err := agent.ViewState(got)
	if err != nil || len(view.RequiredToolKeys) != 0 || !slices.Equal(view.ToolKeys, keys) {
		t.Fatalf("initial visibility altered the authorized or required set: %+v %v", view, err)
	}

	d.ID, d.ChildRunID = "unauthorized-context", "illegal-child"
	d.InitialToolKeys = []string{"mcp.not_authorized"}
	_, err = c.StartNative(t.Context(), rt, child, parent, d, frozen)
	if !errors.Is(err, handoff.ErrInvalidDelegation) || calls != 1 {
		t.Fatalf("an unauthorized initial Tool reached the Agent: err=%v calls=%d", err, calls)
	}
	if _, err := rt.Load(t.Context(), d.ChildRunID); !errors.Is(err, kernel.ErrNotFound) {
		t.Fatalf("unauthorized child created a Run: %v", err)
	}
}
