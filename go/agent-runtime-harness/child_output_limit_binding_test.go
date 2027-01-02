package harness_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/handoff"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/runrelation"
)

// Interrupt only the child's Create acknowledgement. This leaves the original
// parent, relation, invocation input and Kernel control path intact.
type childPolicyCreateCutStore struct {
	*memory.Store
	childID string
	policy  map[string]any
	tamper  bool
}

func (s *childPolicyCreateCutStore) Create(ctx context.Context, record kernel.Record, events []kernel.EventDraft) (kernel.Snapshot, error) {
	if record.Run.LogicalParentRunID == "" {
		return s.Store.Create(ctx, record, events)
	}
	s.childID = record.Run.ID
	cut := rootPolicyCreateCutStore{Store: s.Store, policy: s.policy}
	return cut.Create(ctx, record, events)
}

func (s *childPolicyCreateCutStore) Load(ctx context.Context, id string) (kernel.Snapshot, error) {
	snap, err := s.Store.Load(ctx, id)
	if err == nil && id == s.childID && s.tamper {
		snap.State = bytes.Replace(snap.State, []byte(`"maxModelOutputTokens":512`), []byte(`"maxModelOutputTokens":513`), 1)
	}
	return snap, err
}

func TestNativeChildProtectiveCancelRequiresSealedOrigin(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		actual                    int64
		foreign, tamper, stopRoot bool
	}{
		{name: "missing-ceiling"},
		{name: "changed-ceiling", actual: 512},
		{name: "parent-stop", stopRoot: true},
		{name: "wrong-origin", foreign: true},
		{name: "broken-seal", actual: 512, tamper: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			runs := &childPolicyCreateCutStore{Store: memory.NewStore(), policy: map[string]any{"maxModelOutputTokens": tc.actual}, tamper: tc.tamper}
			if tc.foreign {
				runs.policy["originFingerprint"] = agent.FrozenOriginFingerprint([]byte("other"))
			}
			rt, err := kernel.New(kernel.Dependencies{Store: runs})
			if err != nil {
				t.Fatal(err)
			}
			client := &agentSessionModel{generate: func(model.Request) (model.Response, error) {
				return model.Response{Content: "continue", Continue: true}, nil
			}}
			loop, err := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: client})
			if err != nil {
				t.Fatal(err)
			}
			handoffs, err := handoff.New(handoff.Config{Local: loop, PrepareLocal: true})
			if err != nil {
				t.Fatal(err)
			}
			relations, err := runrelation.New(memory.NewRunRelationStore(), delegationTestClock{})
			if err != nil {
				t.Fatal(err)
			}
			store := harness.NewMemoryStore()
			host, err := harness.NewRunner(harness.Dependencies{Runtime: rt, Agent: loop, Store: store,
				Handoffs: handoffs, Relations: relations, DelegationPolicy: testDelegationPolicyChain{}})
			if err != nil {
				t.Fatal(err)
			}
			started, err := host.StartAgentTurn(ctx, testStartRequest())
			if err != nil {
				t.Fatal(err)
			}
			_, err = host.Delegate(ctx, started.Turn.ID, harness.DelegateRequest{MemberID: "specialist", Goal: "child"})
			if err == nil || runs.childID == "" {
				t.Fatalf("expected interrupted child creation: %v", err)
			}
			child, err := store.GetInvocationByExecutionRefID(ctx, runs.childID)
			if err != nil {
				t.Fatal(err)
			}
			var d handoff.Delegation
			if err := json.Unmarshal(child.Input, &d); err != nil {
				t.Fatal(err)
			}
			if _, err := host.RefreshInvocation(ctx, child.ID); !errors.Is(err, harness.ErrHandoffCancellationUnverified) {
				t.Fatalf("unsafe child observation: %v", err)
			}
			var settled harness.Snapshot
			if tc.stopRoot {
				settled, err = host.Cancel(ctx, started.Turn.ID, "stop")
			} else {
				settled, err = host.CancelSubtask(ctx, started.Turn.ID, d.ID, "stop")
			}
			physical, loadErr := runs.Store.Load(ctx, runs.childID)
			if loadErr != nil || len(client.requests) != 1 {
				t.Fatalf("child calls=%d load=%v", len(client.requests)-1, loadErr)
			}
			if tc.foreign || tc.tamper {
				if !errors.Is(err, harness.ErrHandoffCancellationUnverified) || physical.Run.Status != kernel.RunStatusRunning {
					t.Fatalf("unverified origin stopped: status=%s err=%v", physical.Run.Status, err)
				}
				return
			}
			if err != nil || physical.Run.Status != kernel.RunStatusCancelled || len(settled.Subtasks) != 1 ||
				settled.Subtasks[0].Status != "cancelled" || settled.Subtasks[0].Result != nil || settled.Subtasks[0].Approval != nil {
				t.Fatalf("missing cancellation receipt: status=%s tasks=%+v err=%v", physical.Run.Status, settled.Subtasks, err)
			}
			if _, err := host.RefreshInvocation(ctx, child.ID); err != nil {
				t.Fatalf("cancelled child could not be read: %v", err)
			}
		})
	}
}
