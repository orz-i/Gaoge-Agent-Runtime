package harnesspostgres_test

import (
	"errors"
	"slices"
	"testing"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	harnesspostgres "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness-postgres"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/internal/harnessstore"
	"gorm.io/gorm"
)

func TestControlTurnLocksOnlyOriginalActorAndHost(t *testing.T) {
	_, db := newStoreWithDB(t)
	ctx := t.Context()
	actor := kernel.ActorRef{TenantID: "tenant", ActorID: "actor"}
	host := harness.HostRef{Kind: "turn", ID: "owned"}
	if _, err := harnesspostgres.LockControlTurn(ctx, db, actor, "owned", host); !errors.Is(err, gorm.ErrInvalidTransaction) {
		t.Fatalf("pool accepted: %v", err)
	}
	for _, id := range []string{"owned", "foreign-tenant", "foreign-actor", "other-execution"} {
		session := harnessstore.SessionRecord{ID: id, TenantID: actor.TenantID, ActorID: actor.ActorID, HostThreadKind: "chat", HostThreadID: id}
		if id == "foreign-tenant" {
			session.TenantID = "other"
		}
		if id == "foreign-actor" {
			session.ActorID = "other"
		}
		if err := db.Create(&session).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&harnessstore.TurnRecord{ID: id, SessionID: id, HostTurnKind: host.Kind, HostTurnID: id, Revision: 7, Status: "running", ConfigSnapshotID: id}).Error; err != nil {
			t.Fatal(err)
		}
	}
	tx := db.Begin()
	defer tx.Rollback()
	if used, err := harnesspostgres.HasTurns(ctx, tx); err != nil || !used {
		t.Fatalf("missing turn: %v %v", used, err)
	}
	if rev, err := harnesspostgres.LockControlTurn(ctx, tx, actor, "owned", host); err != nil || rev != 7 {
		t.Fatalf("revision=%d %v", rev, err)
	}
	for _, id := range []string{"foreign-tenant", "foreign-actor", "other-execution"} {
		expected := host
		if id != "other-execution" {
			expected.ID = id
		}
		if _, err := harnesspostgres.LockControlTurn(ctx, tx, actor, id, expected); !errors.Is(err, harness.ErrNotFound) {
			t.Fatalf("foreign turn %s: %v", id, err)
		}
	}
	var unlocked []string
	if err := db.Raw("SELECT id FROM agent_harness_turns ORDER BY id FOR UPDATE SKIP LOCKED").Scan(&unlocked).Error; err != nil || !slices.Equal(unlocked, []string{"foreign-actor", "foreign-tenant", "other-execution"}) {
		t.Fatalf("unlocked turns: %v %v", unlocked, err)
	}
	if err := db.Exec("SELECT id FROM agent_harness_sessions FOR UPDATE NOWAIT").Error; err != nil {
		t.Fatal("session locked along with turn", err)
	}
}
