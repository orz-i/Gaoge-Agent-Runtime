package harness

import "testing"

func TestOriginalInteractionReceiptCannotCertifySameInvocationSibling(t *testing.T) {
	a, owner, responseA, _, _ := continuationReceiptFixture()
	sourceA := auditResolvedInteractionSource(a, owner)
	sourceA.Seq = responseA.Seq - 1
	b := a
	b.ID = "interaction-B"
	sourceB := auditResolvedInteractionSource(b, owner)
	sourceB.Seq = 20
	responseB := auditVerifiedHostReceipt(b, owner)
	responseB.Seq = 21
	store := &proofReadOnlyStore{interactions: []Interaction{a, b}, owners: map[string]Invocation{owner.ID: owner}, items: []Item{sourceA, sourceB, responseB}}
	r := &Runner{store: store}
	if ValidTerminalProjectionProof(t.Context(), a.TurnID, owner.ID, store.interactions, []Invocation{owner}, store.items) {
		t.Fatal("B certified missing A")
	}
	if pending, err := r.resolvedInteractionClaimPending(t.Context(), a.TurnID, owner.ID); err != nil || !pending {
		t.Fatalf("A missing: %t %v", pending, err)
	}
	store.items = append(store.items, responseA)
	if !ValidTerminalProjectionProof(t.Context(), a.TurnID, owner.ID, store.interactions, []Invocation{owner}, store.items) {
		t.Fatal("two original verified receipts rejected")
	}
	if pending, err := r.resolvedInteractionClaimPending(t.Context(), a.TurnID, owner.ID); err != nil || pending {
		t.Fatalf("verified siblings blocked: %t %v", pending, err)
	}
}
