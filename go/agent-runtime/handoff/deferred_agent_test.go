package handoff_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/handoff"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/plugin"
)

type deferredModel struct{ calls int }

func (m *deferredModel) Generate(context.Context, model.Request) (model.Response, error) {
	m.calls++
	return model.Response{Content: "done"}, nil
}

type deferredHost struct{ calls int }

func (*deferredHost) Name() string                            { return "deferred-test-observer" }
func (h *deferredHost) Observe(context.Context, plugin.Event) { h.calls++ }
func deferredFixture(t *testing.T, host *deferredHost) (*kernel.Runtime, *agent.Runner, *deferredModel) {
	t.Helper()
	rt, e := kernel.New(kernel.Dependencies{Store: memory.NewStore()})
	if e != nil {
		t.Fatal(e)
	}
	m := &deferredModel{}
	deps := agent.Dependencies{Runtime: rt, Model: m}
	if host != nil {
		deps.Observers = []plugin.Observer{host}
	}
	r, e := agent.NewRunner(deps)
	if e != nil {
		t.Fatal(e)
	}
	return rt, r, m
}
func TestDeferredAgentPreparesAndOriginalRunnerContinues(t *testing.T) {
	host := &deferredHost{}
	rt, r, m := deferredFixture(t, host)
	c, e := handoff.New(handoff.Config{Local: r, PrepareLocal: true})
	if e != nil {
		t.Fatal(e)
	}
	parent := persistHandoffParent(t, rt, verifiedHandoffParent())
	d := handoff.Delegation{MaxModelOutputTokens: 128, ID: "deferred", MemberID: "local", NativeLocal: true, MemberRevision: "original", ChildRunID: "deferred-child", Goal: "finish", Instructions: "original instructions", Model: "test", ModelOptions: json.RawMessage(`{"temperature":0}`), Status: handoff.StatusQueued}
	// Cancelling the parent Tool context after Prepare must not own the later
	// worker's context. Preparing a native Run must not dispatch.
	ctx, cancel := context.WithCancel(t.Context())
	frozen := []byte("{}")
	got, e := c.StartNative(ctx, rt, r, parent, d, frozen)
	cancel()
	if e != nil || got.Run.Status != kernel.RunStatusRunning || m.calls != 0 || host.calls != 0 {
		t.Fatalf("prepare=%+v err=%v model=%d host=%d", got, e, m.calls, host.calls)
	}
	before, e := rt.Load(t.Context(), d.ChildRunID)
	if e != nil {
		t.Fatal(e)
	}
	request := agent.StartRequest{MaxModelOutputTokens: 128, ID: d.ChildRunID, Actor: parent.Run.Actor, Thread: parent.Run.Thread, RequestID: parent.Run.ID + ":" + d.ID, LogicalParentRunID: parent.Run.ID, OriginFingerprint: agent.FrozenOriginFingerprint(frozen), Goal: d.Goal, Instructions: d.Instructions, Model: d.Model, ModelOptions: d.ModelOptions, DeadlineAt: parent.Run.DeadlineAt, Limits: d.Limits}
	if !r.VerifyFrozenStartRequest(before, request) || !handoff.VerifiedChildRun(d, parent.Run, before) {
		t.Fatal("original frozen request changed")
	}
	if !c.ObservesLocalDelegation(rt, d) || c.LocalAgent(rt) != r {
		t.Fatal("the original Agent cannot observe its child")
	}
	_, e = c.StartNative(t.Context(), rt, r, parent, d, frozen)
	if !errors.Is(e, kernel.ErrAlreadyExists) || host.calls != 0 || m.calls != 0 {
		t.Fatalf("duplicate prepared again: %v", e)
	}
	after, e := rt.Load(t.Context(), d.ChildRunID)
	if e != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("duplicate changed snapshot", e)
	}
	done, e := r.Resume(t.Context(), before.Run.ID, before.Run.Revision)
	if e != nil || done.Run.Status != kernel.RunStatusCompleted || m.calls != 1 || host.calls == 0 {
		t.Fatalf("worker=%+v err=%v model=%d", done.Run, e, m.calls)
	}
	observations := host.calls
	final, e := c.Refresh(t.Context(), parent, d)
	if e != nil || final.Status != handoff.StatusCompleted || m.calls != 1 || host.calls != observations {
		t.Fatalf("refresh=%+v err=%v", final, e)
	}
	foreign := parent
	foreign.Run.Actor.ActorID = "foreign"
	if _, e = c.Refresh(t.Context(), foreign, d); !errors.Is(e, handoff.ErrChildRunUnverified) {
		t.Fatalf("foreign origin accepted: %v", e)
	}
}
