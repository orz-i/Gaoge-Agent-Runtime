package harnesspostgres_test

import (
	"errors"
	"testing"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	harnesspostgres "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness-postgres"
)

func TestRetiredCancellationEffectsRefuseProfileWithoutRewritingHistory(t *testing.T) {
	_, db := newGenerationSQLStore(t)
	// Model an original old-writer row, including an orphaned receipt. No
	// current public AppendItem can create either namespace after the cut.
	for _, original := range []struct{ id, parent string }{
		{"old-claim", "harness.cancel.effect"},
		{"hcanceleffect_orphan", "unrelated-parent"},
		{"hcanceleffectdone_orphan", "unrelated-parent"},
	} {
		if err := db.Exec("INSERT INTO agent_harness_items (id,turn_id,seq,kind,status,run_id,invocation_id,parent_item_id,payload_json,created_at,updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
			original.id, "old-turn", 1, "diagnostic", "started", "old-run", "", original.parent, `{}`, generationClock{}.Now(), generationClock{}.Now()).Error; err != nil {
			t.Fatal(err)
		}
		if _, err := harnesspostgres.New(db); !errors.Is(err, harness.ErrConflict) {
			t.Fatalf("retired cancellation authority reopened: %s %v", original.id, err)
		}
		if err := harnesspostgres.Migrate(db); !errors.Is(err, harness.ErrConflict) {
			t.Fatalf("retired cancellation authority migrated: %s %v", original.id, err)
		}
		var retained struct{ ParentItemID, PayloadJSON string }
		if err := db.Table("agent_harness_items").Select("parent_item_id,payload_json").Where("id = ?", original.id).Take(&retained).Error; err != nil || retained.ParentItemID != original.parent || retained.PayloadJSON != `{}` {
			t.Fatalf("old obligation rewritten: %+v %v", retained, err)
		}
		// Test-owned fixture cleanup only, after confirming no production path
		// changed it. Each case must independently cause profile refusal.
		if err := db.Exec("DELETE FROM agent_harness_items WHERE id = ?", original.id).Error; err != nil {
			t.Fatal(err)
		}
	}
}
