package harness

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func newAuthorityMemoryStore() (*MemoryStore, Interaction, Invocation, Item, Item, Item) {
	i, owner, response, claim, done := continuationReceiptFixture()
	store := NewMemoryStore()
	store.interactions[i.ID] = i
	store.invocations[owner.ID] = owner
	resolved := auditResolvedInteractionSource(i, owner)
	store.items[i.TurnID] = []Item{resolved}
	store.itemIDs[resolved.ID] = resolved
	return store, i, owner, response, claim, done
}

func TestMemoryAuthorityStoreRejectsForgedHostAndContinuationFacts(t *testing.T) {
	for _, tc := range []struct {
		name   string
		stage  string
		mutate func(*Item)
	}{
		{"response-foreign-run", "response", func(v *Item) { v.RunID = "foreign" }},
		{"response-foreign-turn", "response", func(v *Item) { v.TurnID = "foreign" }},
		{"response-wrong-boundary", "response", func(v *Item) {
			v.Payload = json.RawMessage(`{"interactionID":"interaction-A","boundary":"wrong"}`)
		}},
		{"response-mismatched-ID", "response", func(v *Item) { v.ID = "hbizverified_mismatched" }},
		{"claim-wrong-parent", "claim", func(v *Item) { v.ParentItemID = "unrelated" }},
		{"claim-wrong-run", "claim", func(v *Item) { v.RunID = "unrelated" }},
		{"claim-wrong-boundary", "claim", func(v *Item) {
			v.Payload = json.RawMessage(`{"interactionID":"interaction-A","boundary":"wrong"}`)
		}},
		{"claim-wrong-ID", "claim", func(v *Item) { v.ID = "hcontclaim_forged" }},
		{"done-wrong-parent", "done", func(v *Item) { v.ParentItemID = "foreign" }},
		{"done-wrong-run", "done", func(v *Item) { v.RunID = "foreign" }},
		{"done-wrong-boundary", "done", func(v *Item) {
			v.Payload = json.RawMessage(`{"interactionID":"interaction-A","boundary":"wrong"}`)
		}},
		{"done-wrong-ID", "done", func(v *Item) { v.ID = "hcontdone_forged" }},
		{"done-alternate-ID-same-parent", "done", func(v *Item) { v.ID = "new-contradictory-item" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, _, _, response, claim, done := newAuthorityMemoryStore()
			input := map[string]Item{"response": response, "claim": claim, "done": done}
			for _, stage := range []string{"response", "claim", "done"} {
				if stage == tc.stage || stage != "response" {
					break
				}
				if _, fresh, err := store.AppendItem(context.Background(), input[stage]); err != nil || !fresh {
					t.Fatalf("valid prerequisite %s: fresh=%t err=%v", stage, fresh, err)
				}
			}
			bad := input[tc.stage]
			tc.mutate(&bad)
			_, _, err := store.AppendItem(context.Background(), bad)
			if !errors.Is(err, ErrConflict) {
				t.Fatalf("forged %s fact admitted: %v", tc.stage, err)
			}
			items, err := store.ListItems(context.Background(), "turn-A", 0, 20)
			if err != nil {
				t.Fatal(err)
			}
			wantCount := map[string]int{"response": 1, "claim": 2, "done": 2}[tc.stage]
			if len(items) != wantCount {
				t.Fatalf("forged fact was persisted: got %d items want %d", len(items), wantCount)
			}
		})
	}
}

func TestMemoryAuthorityStoreOriginalReceiptAndIdempotentReplays(t *testing.T) {
	store, i, owner, response, claim, done := newAuthorityMemoryStore()
	if _, fresh, err := store.AppendItem(t.Context(), response); err != nil || !fresh {
		t.Fatalf("receipt: %t %v", fresh, err)
	}
	if _, fresh, err := store.AppendItem(t.Context(), response); err != nil || fresh {
		t.Fatalf("replay: %t %v", fresh, err)
	}
	for _, v := range []Item{claim, done} {
		if _, fresh, err := store.AppendItem(t.Context(), v); !errors.Is(err, ErrConflict) || fresh {
			t.Fatalf("retired fact: %t %v", fresh, err)
		}
	}
	facts, err := store.ListItems(t.Context(), i.TurnID, 0, 20)
	if err != nil || len(facts) != 2 || !hasVerifiedInteractionResponse(facts, i, owner) {
		t.Fatalf("original receipt changed: %v", err)
	}
	extra := done
	extra.ID = "another-completion"
	extra.ParentItemID = response.ID
	if _, _, err := store.AppendItem(t.Context(), extra); !errors.Is(err, ErrConflict) {
		t.Fatalf("extra receipt child: %v", err)
	}
}
