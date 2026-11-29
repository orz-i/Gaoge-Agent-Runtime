package harness

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestMemoryRejectsRetiredAuthorityItems(t *testing.T) {
	store := NewMemoryStore()
	for _, item := range []Item{
		{ID: "foreign-root", ParentItemID: "harness.cancel.fence"},
		{ID: "foreign-dispatch", ParentItemID: "harness.execution.dispatch"},
		{ID: "hcancelclosed_unknown"},
		{ID: "hdispatchdone_unknown"},
		{ID: "retired-transfer", Payload: json.RawMessage(`{"boundary":"managed_dispatch_transferred"}`)},
		{ID: "retired-cancel", Payload: json.RawMessage(`{"boundary":"managed_dispatch_cancelled_before_next_effect"}`)},
	} {
		t.Run(item.ID, func(t *testing.T) {
			item.TurnID, item.Kind, item.Status = "turn-A", ItemArtifact, ItemCompleted
			if _, created, err := store.AppendItem(t.Context(), item); !errors.Is(err, ErrConflict) || created {
				t.Fatalf("retired original authority namespace is writable: created=%t err=%v", created, err)
			}
			if _, err := store.GetItem(t.Context(), item.ID); !errors.Is(err, ErrNotFound) {
				t.Fatalf("retired Item was persisted: %v", err)
			}
		})
	}
}
