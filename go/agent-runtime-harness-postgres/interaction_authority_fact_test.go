package harnesspostgres_test

import (
	"errors"
	"testing"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	harnesspostgres "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness-postgres"
)

func TestRetiredHostContinuationFactsRefuseProfile(t *testing.T) {
	store, db := newGenerationSQLStore(t)
	turn, owner, interaction := createWaitingInteractionFixture(t, store, "retired_continuation")
	ids := []string{"hcontclaim_" + interaction.ID, "hcontdone_" + interaction.ID}
	for index, id := range ids {
		item := harness.Item{ID: id, TurnID: turn.ID, InvocationID: owner.ID, RunID: owner.ExecutionRefID,
			Kind: harness.ItemDiagnostic, Status: harness.ItemCompleted, CreatedAt: turn.CreatedAt, UpdatedAt: turn.UpdatedAt}
		if _, _, err := store.AppendItem(t.Context(), item); !errors.Is(err, harness.ErrConflict) {
			t.Fatalf("production writer accepted retired continuation metadata: %v", err)
		}
		parent := "hbizverified_" + interaction.ID
		if index > 0 {
			parent = ids[index-1]
		}
		if err := db.Exec("INSERT INTO agent_harness_items (id,turn_id,seq,kind,status,run_id,invocation_id,parent_item_id,payload_json,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?)",
			item.ID, item.TurnID, index+1, item.Kind, item.Status, item.RunID, item.InvocationID, parent, "{}", item.CreatedAt, item.UpdatedAt).Error; err != nil {
			t.Fatal(err)
		}
	}
	if _, err := harnesspostgres.New(db); !errors.Is(err, harness.ErrConflict) {
		t.Fatalf("retired profile reopened: %v", err)
	}
	if err := harnesspostgres.Migrate(db); !errors.Is(err, harness.ErrConflict) {
		t.Fatalf("retired profile migrated: %v", err)
	}
	var count int64
	if err := db.Table("agent_harness_items").Where("id IN ?", ids).Count(&count).Error; err != nil || count != int64(len(ids)) {
		t.Fatalf("old records changed: count=%d err=%v", count, err)
	}
}
