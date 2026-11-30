package harness_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
)

func TestResolveInteractionValidatesBeforeDurableResolution(t *testing.T) {
	t.Parallel()
	fixture := newInteractionResumeFixture(t)
	fixture.handler.failures = 0
	fixture.handler.validationFailures = 1
	interaction := requestHandledInteraction(t, fixture)
	response := json.RawMessage(`{"candidateID":"candidate-1"}`)
	_, err := fixture.runner.ResolveInteraction(t.Context(), fixture.turnID, interaction.ID, harness.ResolveInteractionRequest{Response: response})
	if !errors.Is(err, errInteractionValidationFixture) {
		t.Fatalf("interaction preflight error = %v", err)
	}
	paused, err := fixture.runner.Load(t.Context(), fixture.turnID)
	if err != nil {
		t.Fatal(err)
	}
	got := interactionByKey(t, paused, "handled-choice")
	if got.Status != harness.InteractionWaiting || len(got.Response) != 0 || paused.Turn.Status != harness.TurnWaitingInput || fixture.handler.calls != 0 || fixture.handler.validationCalls != 1 {
		t.Fatalf("invalid response consumed interaction: interaction=%#v turn=%#v handler=%#v", got, paused.Turn, fixture.handler)
	}
}
func TestResolveInteractionHandlesApplicationResponseBeforeResumingOwner(t *testing.T) {
	fixture := newInteractionResumeFixture(t)
	interaction := requestHandledInteraction(t, fixture)
	response := json.RawMessage(`{"candidateID":"candidate-2"}`)
	assertHandlerFailureKeepsOwnerWaiting(t, fixture, interaction, response)
	resolved := resolveHandledInteraction(t, fixture, interaction, response)
	assertResolvedInteraction(t, resolved, response)
	assertInteractionContinuationCalls(t, fixture, interaction)
	assertHandledInteractionReplayIsSideEffectFree(t, fixture, interaction, response)
}

func TestInteractionRetryUsesNewRunAndPreservesHistoricalResponse(t *testing.T) {
	fixture := newInteractionResumeFixture(t)
	fixture.handler.failures = 0
	first := requestHandledInteraction(t, fixture)
	response := json.RawMessage(`{"candidateID":"original"}`)
	resolved := resolveHandledInteraction(t, fixture, first, response)
	original, ok := harness.TopLevelInvocation(resolved)
	if !ok {
		t.Fatal("original Invocation missing")
	}
	stopped, err := fixture.runner.Cancel(t.Context(), fixture.turnID, "retry the task")
	if err != nil || stopped.Turn.Status != harness.TurnCancelled {
		t.Fatalf("original Run did not stop: %+v %v", stopped.Turn, err)
	}
	retried, err := fixture.runner.RetryInvocation(t.Context(), original.ID)
	owner, ok := harness.TopLevelInvocation(retried)
	if err != nil || !ok || owner.ExecutionRefID == original.ExecutionRefID || fixture.model.calls != 3 || fixture.handler.calls != 1 {
		t.Fatalf("historical response blocked or dispatched on new Run: %+v %v", owner, err)
	}
	if _, err = fixture.runner.ResolveInteraction(t.Context(), fixture.turnID, first.ID, harness.ResolveInteractionRequest{Response: response}); !errors.Is(err, harness.ErrConflict) || fixture.handler.calls != 1 {
		t.Fatalf("stale response entered the replacement Run: %v", err)
	}
	next := requestHandledInteraction(t, fixture)
	if next.ID == first.ID {
		t.Fatal("new Run adopted the previous Interaction identity")
	}
	resolved = resolveHandledInteraction(t, fixture, next, json.RawMessage(`{"candidateID":"replacement"}`))
	if len(resolved.Interactions) != 2 || fixture.handler.calls != 2 || fixture.model.calls != 4 {
		t.Fatalf("new response failed to converge: interactions=%+v handler=%d model=%d", resolved.Interactions, fixture.handler.calls, fixture.model.calls)
	}
}

func assertWaitingInteraction(t *testing.T, snapshot harness.Snapshot) harness.Interaction {
	t.Helper()
	if snapshot.Turn.Status != harness.TurnWaitingInput {
		t.Fatalf("waiting interaction snapshot = %#v", snapshot)
	}
	var interaction harness.Interaction
	for _, candidate := range snapshot.Interactions {
		if candidate.Status == harness.InteractionWaiting {
			if interaction.ID != "" {
				t.Fatal("more than one waiting Interaction")
			}
			interaction = candidate
		}
	}
	invocation, ok := harness.TopLevelInvocation(snapshot)
	if !ok || interaction.ID == "" || interaction.InvocationID != invocation.ID || len(interaction.Response) != 0 {
		t.Fatalf("waiting interaction = %#v", interaction)
	}
	if invocation.Status != harness.InvocationWaitingInput {
		t.Fatalf("waiting invocation = %#v", invocation)
	}
	if countInteractionItems(snapshot.Items, harness.ItemWaiting) != len(snapshot.Interactions) {
		t.Fatalf("waiting interaction items = %#v", snapshot.Items)
	}
	return interaction
}
func assertResolvedInteraction(t *testing.T, snapshot harness.Snapshot, response json.RawMessage) {
	t.Helper()
	if snapshot.Turn.Status != harness.TurnRunning || len(snapshot.Interactions) != 1 {
		t.Fatalf("resolved interaction snapshot = %#v", snapshot)
	}
	interaction := snapshot.Interactions[0]
	if interaction.Status != harness.InteractionResolved || string(interaction.Response) != string(response) {
		t.Fatalf("resolved interaction = %#v", interaction)
	}
	invocation, ok := harness.TopLevelInvocation(snapshot)
	if !ok || invocation.Status != harness.InvocationRunning {
		t.Fatalf("resolved invocation = %#v", invocation)
	}
	if countInteractionItems(snapshot.Items, harness.ItemCompleted) != 1 {
		t.Fatalf("completed interaction items = %#v", snapshot.Items)
	}
}
func invocationByID(t *testing.T, snapshot harness.Snapshot, id string) harness.Invocation {
	t.Helper()
	for _, invocation := range snapshot.Invocations {
		if invocation.ID == id {
			return invocation
		}
	}
	t.Fatalf("missing invocation %s: %#v", id, snapshot.Invocations)
	return harness.Invocation{}
}
func interactionByKey(t *testing.T, snapshot harness.Snapshot, key string) harness.Interaction {
	t.Helper()
	for _, interaction := range snapshot.Interactions {
		if interaction.Key == key {
			return interaction
		}
	}
	t.Fatalf("missing interaction %s: %#v", key, snapshot.Interactions)
	return harness.Interaction{}
}
func countInteractionItems(items []harness.Item, status harness.ItemStatus) int {
	count := 0
	for _, item := range items {
		if item.Kind == harness.ItemInteraction && item.Status == status {
			count++
		}
	}
	return count
}

type recordingInteractionResponseHandler struct {
	calls              int
	interactionID      string
	actorID            string
	failures           int
	validationCalls    int
	validationFailures int
}
type interactionResumeFixture struct {
	runner  *harness.Runner
	turnID  string
	rootID  string
	handler *recordingInteractionResponseHandler
	model   *recordingInteractionModel
}

func newInteractionResumeFixture(t *testing.T) interactionResumeFixture {
	t.Helper()
	runtime, err := kernel.New(kernel.Dependencies{Store: memory.NewStore()})
	if err != nil {
		t.Fatal(err)
	}
	store := harness.NewMemoryStore()
	handler := &recordingInteractionResponseHandler{failures: 1}
	agentModel := &recordingInteractionModel{}
	loop, err := agent.NewRunner(agent.Dependencies{Runtime: runtime, Model: agentModel})
	if err != nil {
		t.Fatal(err)
	}
	runner, err := harness.NewRunner(harness.Dependencies{Runtime: runtime, Agent: loop, Store: store, Interactions: handler})
	if err != nil {
		t.Fatal(err)
	}
	started, err := runner.StartAgentTurn(t.Context(), testStartRequest())
	root, ok := harness.TopLevelInvocation(started)
	if err != nil || !ok || started.Turn.Status != harness.TurnRunning || agentModel.calls != 1 {
		t.Fatalf("first native activation did not yield: %+v %v", started.Turn, err)
	}
	return interactionResumeFixture{runner: runner, turnID: started.Turn.ID, rootID: root.ID, handler: handler, model: agentModel}
}
func requestHandledInteraction(t *testing.T, fixture interactionResumeFixture) harness.Interaction {
	t.Helper()
	waiting, err := fixture.runner.RequestInteraction(t.Context(), fixture.turnID, harness.RequestInteraction{InvocationID: fixture.rootID, ApplicationRef: &harness.HostRef{Kind: "story", ID: "story_1"}, ArtifactRefs: []harness.HostRef{{Kind: "story_candidate_portfolio", ID: "portfolio_1"}}, Key: "handled-choice", Kind: harness.InteractionChoice, Schema: json.RawMessage(`{"type":"object"}`)})
	if err != nil {
		t.Fatal(err)
	}
	return assertWaitingInteraction(t, waiting)
}
func assertHandlerFailureKeepsOwnerWaiting(t *testing.T, fixture interactionResumeFixture, interaction harness.Interaction, response json.RawMessage) {
	t.Helper()
	_, err := fixture.runner.ResolveInteraction(t.Context(), fixture.turnID, interaction.ID, harness.ResolveInteractionRequest{Response: response})
	if !errors.Is(err, errInteractionHandlerFixture) {
		t.Fatalf("first application handler error = %v", err)
	}
	paused, err := fixture.runner.Load(t.Context(), fixture.turnID)
	if err != nil || paused.Turn.Status != harness.TurnWaitingInput || invocationByID(t, paused, fixture.rootID).Status != harness.InvocationWaitingInput || interactionByKey(t, paused, "handled-choice").Status != harness.InteractionResolved || fixture.model.calls != 1 {
		t.Fatalf("proven no-effect failure advanced the Run: turn=%s calls=%d err=%v", paused.Turn.Status, fixture.model.calls, err)
	}
}
func resolveHandledInteraction(t *testing.T, fixture interactionResumeFixture, interaction harness.Interaction, response json.RawMessage) harness.Snapshot {
	t.Helper()
	resolved, err := fixture.runner.ResolveInteraction(t.Context(), fixture.turnID, interaction.ID, harness.ResolveInteractionRequest{Response: response})
	if err != nil {
		t.Fatalf("resolve handled interaction: %v", err)
	}
	return resolved
}
func assertInteractionContinuationCalls(t *testing.T, fixture interactionResumeFixture, interaction harness.Interaction) {
	t.Helper()
	if fixture.handler.calls != 2 || fixture.model.calls != 2 || fixture.handler.interactionID != interaction.ID {
		t.Fatalf("interaction continuation calls: handler=%d model=%d interaction=%q", fixture.handler.calls, fixture.model.calls, fixture.handler.interactionID)
	}
}
func assertHandledInteractionReplayIsSideEffectFree(t *testing.T, fixture interactionResumeFixture, interaction harness.Interaction, response json.RawMessage) {
	t.Helper()
	if _, err := fixture.runner.ResolveInteraction(t.Context(), fixture.turnID, interaction.ID, harness.ResolveInteractionRequest{Response: response}); err != nil {
		t.Fatalf("replay handled interaction: %v", err)
	}
	if fixture.handler.calls != 2 || fixture.model.calls != 2 {
		t.Fatalf("resolved replay repeated side effects: handler=%d model=%d", fixture.handler.calls, fixture.model.calls)
	}
}

var errInteractionHandlerFixture = errors.New("interaction handler fixture")
var errInteractionValidationFixture = errors.New("interaction validation fixture")

func (handler *recordingInteractionResponseHandler) ValidateInteractionResponse(_ context.Context, response harness.InteractionResponseContext) error {
	handler.validationCalls++
	if response.Session.Actor.ActorID == "" || response.Interaction.ApplicationRef == nil || len(response.Interaction.ArtifactRefs) != 1 {
		return errInteractionValidationFixture
	}
	if handler.validationFailures > 0 {
		handler.validationFailures--
		return errInteractionValidationFixture
	}
	return nil
}
func (handler *recordingInteractionResponseHandler) HandleInteractionResponse(_ context.Context, response harness.InteractionResponseContext) (harness.InteractionResponseResult, error) {
	handler.calls++
	handler.interactionID = response.Interaction.ID
	handler.actorID = response.Session.Actor.ActorID
	if handler.failures > 0 {
		handler.failures--
		return harness.InteractionResponseResult{}, errors.Join(harness.ErrInteractionNoEffect, errInteractionHandlerFixture)
	}
	return harness.InteractionResponseResult{}, nil
}

type recordingInteractionModel struct {
	calls int
}

func (client *recordingInteractionModel) Generate(context.Context, model.Request) (model.Response, error) {
	client.calls++
	return model.Response{Content: "continue", Continue: true}, nil
}
