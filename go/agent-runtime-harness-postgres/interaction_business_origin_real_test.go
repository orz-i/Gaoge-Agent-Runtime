package harnesspostgres_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	postgres "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-postgres"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
)

type sqlInteractionApplication struct{ models, responses int }

func (f *sqlInteractionApplication) Generate(context.Context, model.Request) (model.Response, error) {
	f.models++
	return model.Response{Content: "waiting for input", Continue: true}, nil
}

func (f *sqlInteractionApplication) HandleInteractionResponse(_ context.Context, input harness.InteractionResponseContext) (harness.InteractionResponseResult, error) {
	f.responses++
	if string(input.Interaction.Response) != `{"candidate":"original"}` {
		return harness.InteractionResponseResult{}, harness.ErrConflict
	}
	return harness.InteractionResponseResult{OutputRefs: []harness.HostRef{{Kind: "candidate", ID: "original"}}}, nil
}

func TestRealPostgresModifiedBusinessResponseCannotBorrowOriginalEffect(t *testing.T) {
	first, second, db := realAuthorityStorePair(t)
	if err := postgres.Migrate(db); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	rt, err := kernel.New(kernel.Dependencies{Store: postgres.NewKernelStore(db)})
	if err != nil {
		t.Fatal(err)
	}
	app := &sqlInteractionApplication{}
	loop, err := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: app})
	if err != nil {
		t.Fatal(err)
	}
	build := func(store harness.Store) *harness.Runner {
		r, err := harness.NewRunner(harness.Dependencies{Runtime: rt, Agent: loop, Store: store, Interactions: app})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	owner := build(first)
	started, err := owner.StartAgentTurn(ctx, harness.StartRequest{
		HostThread: harness.HostRef{Kind: "conversation", ID: "business-thread"},
		HostTurn:   harness.HostRef{Kind: "conversation_turn", ID: "business-turn"},
		Actor:      kernel.ActorRef{TenantID: "tenant", ActorID: "actor"},
		Thread:     kernel.ThreadRef{Kind: "conversation", ID: "business-thread"},
		Goal:       "select candidate",
		Config:     harness.ConfigSnapshot{Environment: harness.VersionRef{ID: "test", Revision: 1}, AgentSpec: harness.AgentSpec{Model: "fixture"}},
	})
	root, ok := harness.TopLevelInvocation(started)
	if err != nil || !ok || started.Turn.Status != harness.TurnRunning {
		t.Fatalf("waiting fixture: %+v %v", started.Turn, err)
	}
	waiting, err := owner.RequestInteraction(ctx, started.Turn.ID, harness.RequestInteraction{
		InvocationID: root.ID, Key: "candidate", Kind: harness.InteractionChoice,
		Schema: json.RawMessage(`{"type":"object"}`),
	})
	if err != nil || len(waiting.Interactions) != 1 {
		t.Fatalf("interaction fixture: %+v %v", waiting.Interactions, err)
	}
	const original = `{"candidate":"original"}`
	id := waiting.Interactions[0].ID
	effectID := "interaction:" + kernel.Digest([2]string{root.ExecutionRefID, id})
	_, err = owner.ResolveInteraction(ctx, started.Turn.ID, id, harness.ResolveInteractionRequest{Response: json.RawMessage(original)})
	if err != nil || app.responses != 1 || app.models != 2 {
		effect, loadErr := rt.LoadEffect(ctx, effectID)
		t.Fatalf("original interaction did not run exactly once: phase=%s responses=%d models=%d err=%v effectError=%v", effect.Phase, app.responses, app.models, err, loadErr)
	}
	before, err := rt.LoadEffect(ctx, effectID)
	if err != nil || before.Phase != kernel.EffectConsumed {
		t.Fatalf("missing original native response: %+v %v", before, err)
	}
	corrupt := `{"candidate":"modified"}`
	if err := db.Exec("UPDATE agent_harness_interactions SET response_json = ? WHERE id = ?", corrupt, id).Error; err != nil {
		t.Fatal(err)
	}
	changed, err := second.GetInteraction(ctx, id)
	if err != nil || string(changed.Response) != corrupt {
		t.Fatalf("second connection did not see corrupted fixture: %+v %v", changed, err)
	}
	reopened := build(second)
	if _, err = reopened.Refresh(ctx, started.Turn.ID); !errors.Is(err, kernel.ErrConflict) {
		t.Fatalf("modified business response borrowed original native outcome: %v", err)
	}
	after, err := rt.LoadEffect(ctx, effectID)
	if err != nil || !reflect.DeepEqual(after, before) || app.responses != 1 || app.models != 2 {
		t.Fatalf("recovery changed or replayed original result: responses=%d models=%d err=%v", app.responses, app.models, err)
	}
	if err := db.Exec("UPDATE agent_harness_interactions SET response_json = ? WHERE id = ?", original, id).Error; err != nil {
		t.Fatal(err)
	}
	if _, err = reopened.Refresh(ctx, started.Turn.ID); err != nil || app.responses != 1 || app.models != 2 {
		t.Fatalf("exact persisted response failed projection recovery: responses=%d models=%d err=%v", app.responses, app.models, err)
	}
}

// A second Host answer cannot be committed through ResolveInteraction.
// This is enforced under the Store's original Turn/Invocation CAS for both
// Memory and SQL; the obsolete general UpdateInteraction port was removed.
func TestSQLResolveInteractionIsSoleBusinessResponseCAS(t *testing.T) {
	store := newStore(t)
	_, _, i := createWaitingInteractionFixture(t, store, "sole_response_cas")
	i.Status = harness.InteractionResolved
	i.Response = json.RawMessage(`{"ok":true}`)
	first, err := store.ResolveInteraction(t.Context(), i, i.Revision)
	if err != nil {
		t.Fatalf("first response CAS failed: %v", err)
	}
	other := first.Interaction
	other.Response = json.RawMessage(`{"ok":false}`)
	if _, err := store.ResolveInteraction(t.Context(), other, first.Interaction.Revision); !errors.Is(err, harness.ErrConflict) {
		t.Fatalf("second Host response overwrote original resolved answer: %v", err)
	}
	original, err := store.GetInteraction(t.Context(), i.ID)
	if err != nil || string(original.Response) != string(i.Response) {
		t.Fatalf("original committed response was modified: %v %+v", err, original)
	}
}
