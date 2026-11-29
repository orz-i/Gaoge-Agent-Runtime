package harness

import (
	"encoding/json"
	"testing"
)

func continuationReceiptFixture() (Interaction, Invocation, Item, Item, Item) {
	interaction := Interaction{
		ID: "interaction-A", TurnID: "turn-A", InvocationID: "owner-A", Status: InteractionResolved,
	}
	owner := Invocation{ID: "owner-A", TurnID: "turn-A", ExecutionRefID: "run-A", Status: InvocationRunning}
	response := auditVerifiedHostReceipt(interaction, owner)
	response.Seq = 11
	claim := Item{
		ID: stableID("hcontclaim", interaction.ID), TurnID: interaction.TurnID,
		Seq: 12, InvocationID: owner.ID, RunID: owner.ExecutionRefID,
		Kind: ItemDiagnostic, Status: ItemStarted, ParentItemID: response.ID,
		Payload: json.RawMessage(`{"interactionID":"interaction-A","boundary":"runtime_continuation_claimed"}`),
	}
	completed := Item{
		ID: stableID("hcontdone", interaction.ID), TurnID: interaction.TurnID,
		Seq: 13, InvocationID: owner.ID, RunID: owner.ExecutionRefID,
		Kind: ItemDiagnostic, Status: ItemCompleted, ParentItemID: claim.ID,
		Payload: json.RawMessage(`{"interactionID":"interaction-A","boundary":"runtime_continuation_completed"}`),
	}
	return interaction, owner, response, claim, completed
}

func TestRetiredInteractionContinuationFactsNeverAuthorizeNativeResume(t *testing.T) {
	i, owner, response, claim, done := continuationReceiptFixture()
	source := auditResolvedInteractionSource(i, owner)
	source.Seq = response.Seq - 1
	if !hasVerifiedInteractionResponse([]Item{source, response}, i, owner) {
		t.Fatal("original response lost")
	}
	for _, v := range []Item{claim, done} {
		if VerifiedInteractionAuthorityAppend(v, i, owner, []Item{source, response}) {
			t.Fatal("retired authority accepted")
		}
		if hasVerifiedInteractionResponse([]Item{source, response, v}, i, owner) {
			t.Fatal("historical retired authority accepted")
		}
	}
}
