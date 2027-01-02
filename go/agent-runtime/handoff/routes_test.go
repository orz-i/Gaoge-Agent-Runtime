package handoff_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/handoff"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

func TestRoutesSeparateLocalProofFromRemoteResolution(t *testing.T) {
	rt, original, provider := deferredFixture(t, &deferredHost{})
	resolves := 0
	c, err := handoff.New(handoff.Config{Local: original, PrepareLocal: true,
		Remote: handoff.ChildRunnerResolverFunc(func(context.Context, handoff.Delegation) (handoff.ChildRunner, error) {
			resolves++
			return original, nil // A same-Kernel Agent cannot impersonate a remote shadow.
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	local := handoff.Delegation{MaxModelOutputTokens: 128, ID: "local", MemberID: "local", NativeLocal: true, ChildRunID: "local-child", Goal: "finish", Model: "test", Status: handoff.StatusQueued}
	remote := handoff.Delegation{ID: "remote", MemberID: "remote", Remote: true, ChildRunID: "remote-child", Goal: "remote goal", Status: handoff.StatusQueued}
	if !c.ObservesLocalDelegation(rt, local) || c.LocalAgent(rt) != original {
		t.Fatal("original native Agent was not selected")
	}
	if c.ObservesLocalDelegation(rt, remote) || resolves != 0 {
		t.Fatal("remote proof resolved or accepted")
	}
	parent := persistHandoffParent(t, rt, verifiedHandoffParent())
	if _, err = c.StartNative(t.Context(), rt, original, parent, local, []byte("{}")); err != nil || provider.calls != 0 || resolves != 0 {
		t.Fatalf("local Prepare: %v", err)
	}
	if _, err = c.StartOrLoad(t.Context(), parent, remote); !errors.Is(err, handoff.ErrInvalidDelegation) || resolves != 1 || provider.calls != 0 {
		t.Fatalf("remote twin started: %v", err)
	}
	if _, err = c.Refresh(t.Context(), parent, remote); !errors.Is(err, handoff.ErrInvalidDelegation) || resolves != 2 {
		t.Fatalf("remote twin observed: %v", err)
	}
	second, err := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: &deferredModel{}})
	if err != nil {
		t.Fatal(err)
	}
	foreign, _, _ := deferredFixture(t, nil)
	if c.LocalAgent(rt) == second || c.ObservesLocalDelegation(foreign, local) {
		t.Fatal("replacement accepted")
	}
	local.ID, local.ChildRunID = "replacement", "replacement-child"
	if _, err = c.StartNative(t.Context(), rt, second, parent, local, []byte("{}")); !errors.Is(err, handoff.ErrInvalidDelegation) {
		t.Fatal("replacement accepted")
	}
}

func TestRemoteResolverIsolationAndUnavailableRoute(t *testing.T) {
	d := remoteHandoff()
	d.Status, d.Result = handoff.StatusRunning, []byte("{\"original\":true}")
	before := d
	before.Result = append([]byte(nil), d.Result...)
	cause := errors.New("unavailable")
	c, err := handoff.New(handoff.Config{Remote: handoff.ChildRunnerResolverFunc(func(_ context.Context, v handoff.Delegation) (handoff.ChildRunner, error) {
		v.Result[0] = '!'
		return nil, cause
	})})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Refresh(t.Context(), verifiedHandoffParent(), d); !errors.Is(err, handoff.ErrChildUnavailable) ||
		!errors.Is(err, cause) || !reflect.DeepEqual(before, d) || c.LocalAgent(&kernel.Runtime{}) != nil {
		t.Fatalf("resolver mutated original or lent local authority: %v", err)
	}
}

func TestConfigRejectsMissingNativeComposition(t *testing.T) {
	resolver := handoff.ChildRunnerResolverFunc(func(context.Context, handoff.Delegation) (handoff.ChildRunner, error) {
		t.Fatal("configuration must not resolve a route")
		return nil, nil
	})
	for _, config := range []handoff.Config{{}, {PrepareLocal: true}, {Remote: resolver, PrepareLocal: true}} {
		if _, err := handoff.New(config); !errors.Is(err, handoff.ErrInvalidDelegation) {
			t.Fatalf("invalid composition accepted: %+v %v", config, err)
		}
	}
}
