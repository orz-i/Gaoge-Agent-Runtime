package handoff_test

import (
	"context"
	"errors"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/handoff"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

func TestRemoteControlCannotCancelDeferredNativeChild(t *testing.T) {
	rt, original, model := deferredFixture(t, &deferredHost{})
	c, err := handoff.New(handoff.Config{Local: original, PrepareLocal: true})
	if err != nil {
		t.Fatal(err)
	}
	parent := persistHandoffParent(t, rt, verifiedHandoffParent())
	local := handoff.Delegation{MaxModelOutputTokens: 128, ID: "local", MemberID: "local", NativeLocal: true, ChildRunID: "deferred-local", Goal: "finish", Model: "test", Status: handoff.StatusQueued}
	child, err := c.StartNative(t.Context(), rt, original, parent, local, []byte("{}"))
	if err != nil || child.Run.Status != kernel.RunStatusRunning || model.calls != 0 {
		t.Fatalf("original Prepare: %v, calls=%d", err, model.calls)
	}
	if !c.PreparesLocal() || !c.ObservesLocalDelegation(rt, local) {
		t.Fatal("original prepared native route unavailable")
	}
	routed, err := handoff.New(handoff.Config{Local: original, PrepareLocal: true, Remote: handoff.ChildRunnerResolverFunc(func(context.Context, handoff.Delegation) (handoff.ChildRunner, error) {
		return original, nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	foreign := local
	foreign.MemberID = "remote"
	foreign.Remote, foreign.NativeLocal, foreign.Model = true, false, ""
	_, err = routed.CancelRemoteDelegation(t.Context(), rt, foreign, parent.Run, child)
	if routed.ObservesLocalDelegation(rt, foreign) || !errors.Is(err, handoff.ErrChildRunUnverified) {
		t.Fatal("remote same-Kernel twin borrowed local execution authority")
	}
	after, err := rt.Load(t.Context(), child.Run.ID)
	if err != nil || after.Run.Revision != child.Run.Revision || after.Run.Status != kernel.RunStatusRunning {
		t.Fatalf("rejected remote control changed the native child: %+v %v", after.Run, err)
	}
}
