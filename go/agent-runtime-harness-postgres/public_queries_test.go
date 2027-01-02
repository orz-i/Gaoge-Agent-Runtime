package harnesspostgres_test

import (
	"encoding/json"
	"testing"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/internal/harnessstore"
)

func TestPublicTurnConfigTenantAndActorScope(t *testing.T) {
	store, db := newStoreWithDB(t)
	for _, id := range []string{"owned", "foreign-tenant", "foreign-actor"} {
		tenant, actor := "tenant", "actor"
		if id == "foreign-tenant" {
			tenant = "other"
		}
		if id == "foreign-actor" {
			actor = "other"
		}
		raw, err := json.Marshal(harness.ConfigSnapshot{ID: "config-" + id, TurnID: "turn-" + id, AgentSpec: harness.AgentSpec{MaxModelOutputTokens: 128, Model: "model-" + id}})
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range []any{
			&harnessstore.SessionRecord{ID: id, TenantID: tenant, ActorID: actor, HostThreadKind: "chat", HostThreadID: id},
			&harnessstore.TurnRecord{ID: "turn-" + id, SessionID: id, Status: "completed", ConfigSnapshotID: "config-" + id},
			&harnessstore.ConfigRecord{ID: "config-" + id, TurnID: "turn-" + id, ContentHash: id, PayloadJSON: string(raw)},
		} {
			if err = db.Create(row).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	values, err := store.ListTurnConfigs(t.Context(), harness.TurnConfigQuery{TenantID: "tenant", ActorID: "actor", TurnIDs: []string{"turn-owned", "turn-foreign-tenant", "turn-foreign-actor"}})
	if err != nil || len(values) != 1 || values[0].Config.Model != "model-owned" {
		t.Fatalf("values=%v err=%v", values, err)
	}
}
