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
)

type deferredStructuredModel struct{ calls int }

func (*deferredStructuredModel) Capabilities(_ context.Context, modelID string) (model.Capabilities, error) {
	return model.Capabilities{StructuredJSONSchema: modelID == "typed-child"}, nil
}
func (m *deferredStructuredModel) Generate(_ context.Context, r model.Request) (model.Response, error) {
	m.calls++
	if r.OutputContract == nil || r.OutputContract.Name != "named_answer" {
		return model.Response{}, model.ErrCapabilityUnavailable
	}
	return model.Response{Content: `{"answer":"verified"}`}, nil
}

func TestHandoffFreezesAndVerifiesIndependentChildOutputContract(t *testing.T) {
	const schema = `{"type":"object","properties":{"answer":{"type":"string"}},"required":["answer"],"additionalProperties":false}`
	store := memory.NewStore()
	runtime, err := kernel.New(kernel.Dependencies{Store: store})
	if err != nil {
		t.Fatal(err)
	}
	modelClient := &deferredStructuredModel{}
	runner, err := agent.NewRunner(agent.Dependencies{Runtime: runtime, Model: modelClient})
	if err != nil {
		t.Fatal(err)
	}
	coordinator, err := handoff.New(handoff.Config{Local: runner, PrepareLocal: true})
	if err != nil {
		t.Fatal(err)
	}
	parent := persistHandoffParent(t, runtime, verifiedHandoffParent())
	original := handoff.Delegation{
		MaxModelOutputTokens: 128,
		ID:                   "typed-delegation", MemberID: "named", NativeLocal: true, MemberRevision: "r1",
		ChildRunID: "typed-child-run", Goal: "produce typed result", Model: "typed-child",
		Status:         handoff.StatusQueued,
		OutputContract: &model.OutputContract{Name: "named_answer", Schema: json.RawMessage(schema)},
	}
	frozen := []byte("{}")
	prepared, err := coordinator.StartNative(t.Context(), runtime, runner, parent, original, frozen)
	if err != nil || prepared.Run.Status != kernel.RunStatusRunning || modelClient.calls != 0 {
		t.Fatalf("preparation dispatched model or lost pending child: %+v err=%v", prepared, err)
	}
	child, err := runtime.Load(t.Context(), original.ChildRunID)
	if err != nil {
		t.Fatal(err)
	}
	view, err := agent.ViewState(child)
	if err != nil || !reflect.DeepEqual(view.OutputContract, original.OutputContract) || !handoff.VerifiedChildRun(original, parent.Run, child) {
		t.Fatalf("physical child lost original output schema: %+v err=%v", view, err)
	}
	modified := original
	modified.OutputContract = model.CloneOutputContract(original.OutputContract)
	modified.OutputContract.Name = "foreign_answer"
	if _, err := coordinator.StartNative(t.Context(), runtime, runner, parent, modified, []byte("{\"other\":true}")); !errors.Is(err, kernel.ErrAlreadyExists) {
		t.Fatalf("same-ID forged output contract borrowed original run: %v", err)
	}
	if handoff.VerifiedChildRun(modified, parent.Run, child) {
		t.Fatal("same-ID child with another output schema was verified")
	}
	completed, err := runner.Resume(t.Context(), child.Run.ID, child.Run.Revision)
	if err != nil || completed.Run.Status != kernel.RunStatusCompleted || modelClient.calls != 1 {
		t.Fatalf("original typed child could not complete: status=%s err=%v calls=%d", completed.Run.Status, err, modelClient.calls)
	}
	final, err := coordinator.Refresh(t.Context(), parent, original)
	if err != nil || final.Status != handoff.StatusCompleted || modelClient.calls != 1 {
		t.Fatalf("original Handoff lost its immutable structured result: %+v err=%v", final, err)
	}
	if _, err := coordinator.Refresh(t.Context(), parent, modified); !errors.Is(err, handoff.ErrChildRunUnverified) {
		t.Fatalf("forged child schema refreshed another physical run: %v", err)
	}
	if _, err := coordinator.StartNative(t.Context(), runtime, runner, parent, original, frozen); !errors.Is(err, kernel.ErrAlreadyExists) || modelClient.calls != 1 {
		t.Fatalf("terminal typed child replayed the Model: err=%v calls=%d", err, modelClient.calls)
	}
}

// A non-native child may have performed remote work even when its returned
// Run snapshot cannot later prove an enforced strict output contract. Prevent
// dispatch at the existing Handoff child-resolution boundary, not after Send.
func TestHandoffRejectsUnattestableStrictOutputBeforeRemoteEffects(t *testing.T) {
	const schema = `{"type":"object","properties":{"answer":{"type":"string"}},"required":["answer"],"additionalProperties":false}`
	d := remoteHandoff()
	d.OutputContract = &model.OutputContract{Name: "answer", Schema: json.RawMessage(schema)}
	parent := verifiedHandoffParent()
	for _, localAlsoConfigured := range []bool{false, true} {
		t.Run(map[bool]string{true: "mixed", false: "remote-only"}[localAlsoConfigured], func(t *testing.T) {
			_, local, provider := deferredFixture(t, nil)
			config := handoff.Config{Remote: handoff.ChildRunnerResolverFunc(func(context.Context, handoff.Delegation) (handoff.ChildRunner, error) {
				t.Fatal("an unsupported output contract reached remote resolution")
				return nil, nil
			})}
			if localAlsoConfigured {
				config.Local = local
			}
			c, err := handoff.New(config)
			if err != nil {
				t.Fatal(err)
			}
			if result, startErr := c.StartOrLoad(t.Context(), parent, d); !errors.Is(startErr, handoff.ErrInvalidDelegation) ||
				result.ID != "" || provider.calls != 0 {
				t.Fatalf("unsupported strict child reached an executor: %+v %v", result, startErr)
			}
			if result, refreshErr := c.Refresh(t.Context(), parent, d); !errors.Is(refreshErr, handoff.ErrInvalidDelegation) ||
				result.ID != "" || provider.calls != 0 {
				t.Fatalf("unsupported strict child could observe foreign Run: %+v %v", result, refreshErr)
			}
		})
	}
}
