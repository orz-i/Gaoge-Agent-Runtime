package harnesspostgres_test

import (
	"errors"
	"os"
	"testing"
	"time"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	harnesspostgres "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness-postgres"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/internal/harnessstore"
	"gorm.io/gorm"
)

func TestRealPostgresActorScopeLocksAndChecksRetryHistory(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	ctx := t.Context()
	db, _ := openIsolatedHarnessPostgres(t, dsn)
	if err := harnesspostgres.Migrate(db); err != nil {
		t.Fatal(err)
	}
	actor := kernel.ActorRef{TenantID: "tenant", ActorID: "user"}
	add := func(who kernel.ActorRef, id string) kernel.CreationOwner {
		t.Helper()
		o, err := harnesspostgres.ScopeOwner(who, harness.HostRef{Kind: "thread", ID: id}, harness.HostRef{Kind: "submission", ID: id})
		if err != nil {
			t.Fatal(err)
		}
		session := harnessstore.SessionRecord{ID: o.SessionID, HostThreadKind: o.HostThreadKind, HostThreadID: id, TenantID: who.TenantID, ActorID: who.ActorID, Revision: 1}
		turn := harnessstore.TurnRecord{ID: o.TurnID, SessionID: o.SessionID, HostTurnKind: o.HostTurnKind, HostTurnID: id, ConfigSnapshotID: "config", Status: "completed", Revision: 1}
		if err := db.Create(&session).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&turn).Error; err != nil {
			t.Fatal(err)
		}
		return o
	}
	o := add(actor, "target")
	foreign := add(kernel.ActorRef{TenantID: "other", ActorID: actor.ActorID}, "foreign")
	owners := map[string]kernel.CreationOwner{o.TurnID: o}
	prev := harness.Invocation{ID: "invocation", TurnID: o.TurnID, Attempt: 1, Status: harness.InvocationFailed, ExecutionRefID: harness.AgentExecutionRefID("invocation")}
	retry, err := harness.RootRetryTransitionFact(prev, "retry", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	item := harnessstore.ItemRecord{ID: retry.ID, TurnID: o.TurnID, Seq: 1, Kind: string(retry.Kind), Status: string(retry.Status), RunID: retry.RunID, InvocationID: prev.ID, ParentItemID: retry.ParentItemID, PayloadJSON: string(retry.Payload), CreatedAt: retry.CreatedAt}
	inv := harnessstore.InvocationRecord{ID: prev.ID, TurnID: o.TurnID, ExecutionRefID: retry.RunID, Status: "completed", Attempt: 2, Revision: 2}
	if err := db.Create(&item).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&inv).Error; err != nil {
		t.Fatal(err)
	}
	runs := map[string]kernel.Run{
		prev.ExecutionRefID: {ID: prev.ExecutionRefID, Actor: actor, BudgetScopeID: o.TurnID, Status: kernel.RunStatusFailed},
		retry.RunID:         {ID: retry.RunID, Actor: actor, BudgetScopeID: o.TurnID, Status: kernel.RunStatusCompleted},
	}
	if _, err := harnesspostgres.LockActorScope(ctx, db, actor, owners, true); !errors.Is(err, gorm.ErrInvalidTransaction) {
		t.Fatalf("accepted pool: %v", err)
	}
	tx := db.Begin()
	defer tx.Rollback()
	if _, err := harnesspostgres.LockActorScope(ctx, tx, actor, map[string]kernel.CreationOwner{foreign.TurnID: foreign}, false); !errors.Is(err, kernel.ErrConflict) {
		t.Fatalf("foreign owner: %v", err)
	}
	scope, err := harnesspostgres.LockActorScope(ctx, tx, actor, owners, true)
	if err != nil || len(scope.Turns) != 1 || scope.Turns[0].ID != o.TurnID {
		t.Fatalf("turn scope: %+v %v", scope, err)
	}
	if err := scope.Erase(ctx, tx); !errors.Is(err, gorm.ErrInvalidTransaction) {
		t.Fatalf("unverified erase: %v", err)
	}
	if err := db.Exec("SELECT id FROM agent_harness_turns WHERE id=? FOR UPDATE NOWAIT", foreign.TurnID).Error; err != nil {
		t.Fatalf("foreign turn locked: %v", err)
	}
	if err := db.Exec("SELECT id FROM agent_harness_turns WHERE id=? FOR UPDATE NOWAIT", o.TurnID).Error; err == nil {
		t.Fatal("target turn not locked")
	}
	if err := tx.Model(&item).Update("payload_json", "{}").Error; err != nil {
		t.Fatal(err)
	}
	if err := scope.VerifyRuns(ctx, runs); !errors.Is(err, kernel.ErrConflict) {
		t.Fatalf("forged retry fact: %v", err)
	}
	if err := tx.Model(&item).Update("payload_json", string(retry.Payload)).Error; err != nil {
		t.Fatal(err)
	}
	if err := scope.VerifyRuns(ctx, runs); err != nil {
		t.Fatal(err)
	}
	current := runs[retry.RunID]
	current.Actor = foreign.Actor
	runs[retry.RunID] = current
	if err := scope.VerifyRuns(ctx, runs); !errors.Is(err, kernel.ErrConflict) {
		t.Fatalf("foreign run accepted: %v", err)
	}
	if err := scope.Erase(ctx, tx); !errors.Is(err, gorm.ErrInvalidTransaction) {
		t.Fatalf("stale proof retained: %v", err)
	}
	current.Actor = actor
	runs[retry.RunID] = current
	if err := scope.VerifyRuns(ctx, runs); err != nil {
		t.Fatal(err)
	}
	if err := scope.Erase(ctx, db); !errors.Is(err, gorm.ErrInvalidTransaction) {
		t.Fatalf("erase escaped transaction: %v", err)
	}
	if err := scope.Erase(ctx, tx); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit().Error; err != nil {
		t.Fatal(err)
	}
	var remaining []harnessstore.TurnRecord
	if err := db.Find(&remaining).Error; err != nil || len(remaining) != 1 || remaining[0].ID != foreign.TurnID {
		t.Fatalf("wrong survivors: %v %v", remaining, err)
	}
}
