package harness

import "testing"

func TestIndependentRetiredOrContradictoryInteractionFactsFailClosed(t *testing.T) {
	i, owner, response, claim, done := continuationReceiptFixture()
	source := auditResolvedInteractionSource(i, owner)
	source.Seq = response.Seq - 1
	extra := done
	extra.ID = "foreign-response-child"
	extra.ParentItemID = response.ID
	for _, bad := range []Item{claim, done, extra} {
		facts := []Item{source, response, bad}
		if hasVerifiedInteractionResponse(facts, i, owner) || ValidTerminalProjectionProof(t.Context(), i.TurnID, owner.ID, []Interaction{i}, []Invocation{owner}, facts) {
			t.Fatal("retired or contradictory fact accepted")
		}
	}
}
func TestIndependentOriginalInteractionResponseIsReplaySafe(t *testing.T) {
	i, owner, response, _, _ := continuationReceiptFixture()
	source := auditResolvedInteractionSource(i, owner)
	source.Seq = response.Seq - 1
	store := &proofReadOnlyStore{interactions: []Interaction{i}, owners: map[string]Invocation{owner.ID: owner}, items: []Item{source, response}}
	r := &Runner{store: store}
	if verified, err := r.readInteractionResponse(t.Context(), i, owner); err != nil || !verified {
		t.Fatalf("exact original receipt: %t %v", verified, err)
	}
	if pending, err := r.resolvedInteractionClaimPending(t.Context(), i.TurnID, owner.ID); err != nil || pending {
		t.Fatalf("verified original remains blocked: %t %v", pending, err)
	}
}
