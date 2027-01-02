package postgres

import (
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-postgres/models"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"gorm.io/gorm"
)

func TestControlRunOrderMatchesErasure(t *testing.T) {
	ids, err := orderedRunIDs(map[string]string{"b": "z", "a": "z", "z": "", "c": "b", "m": ""})
	if err != nil || !slices.Equal(ids, []string{"m", "z", "a", "b", "c"}) {
		t.Fatalf("lock order: %v %v", ids, err)
	}
	if _, err := orderedRunIDs(map[string]string{"a": "b", "b": "a"}); !errors.Is(err, kernel.ErrConflict) {
		t.Fatalf("cycle: %v", err)
	}
}

func TestControlRunLocksStayOnOriginalTransaction(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	db, _ := openIsolatedRealPostgres(t, dsn)
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	original := snapshotTestRecord("owned")
	actor := original.Run.Actor
	store := NewKernelStore(db)
	for _, id := range []string{"owned", "foreign-tenant", "foreign-actor"} {
		record := snapshotTestRecord(id)
		if id == "foreign-tenant" {
			record.Run.Actor.TenantID = "other"
		}
		if id == "foreign-actor" {
			record.Run.Actor.ActorID = "other"
		}
		if _, err := store.Create(ctx, record, nil); err != nil {
			t.Fatal(err)
		}
	}
	runs := map[string]kernel.Run{"owned": original.Run, "uncreated": {ID: "uncreated", Actor: actor, LogicalParentRunID: "owned"}}
	if !errors.Is(LockControlRuns(ctx, db, actor, runs), gorm.ErrInvalidTransaction) {
		t.Fatal("unscoped connection accepted")
	}
	tx := db.Begin()
	defer tx.Rollback()
	if err := LockControlRuns(ctx, tx, actor, runs); err != nil {
		t.Fatal(err)
	}
	stale := original.Run
	stale.Frontier = "different"
	if err := LockControlRuns(ctx, tx, actor, map[string]kernel.Run{"owned": stale}); !errors.Is(err, kernel.ErrConflict) {
		t.Fatalf("changed frontier: %v", err)
	}
	for _, id := range []string{"foreign-tenant", "foreign-actor"} {
		forged := original.Run
		forged.ID = id
		if err := LockControlRuns(ctx, tx, actor, map[string]kernel.Run{id: forged}); !errors.Is(err, kernel.ErrConflict) {
			t.Fatalf("foreign run: %v", err)
		}
		if err := LockControlRuns(ctx, tx, actor, map[string]kernel.Run{id: {ID: id, Actor: actor}}); !errors.Is(err, kernel.ErrConflict) {
			t.Fatalf("collision treated as unborn: %v", err)
		}
		if _, _, err := LockControlFrontier(ctx, tx, actor, id, 1); !errors.Is(err, kernel.ErrNotFound) {
			t.Fatalf("foreign effect: %v", err)
		}
	}
	// A corrupt frontier pointing at another actor's effect must not lock or
	// return that effect, even though this run itself passed the owner check.
	effect := models.KernelEffectRecord{ID: "other-effect", RunID: "foreign-actor", Kind: "tool", Phase: "pending", InputJSON: "{}"}
	if err := db.Create(&effect).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Model(&models.KernelRunRecord{}).Where("run_id = ?", original.Run.ID).UpdateColumn("frontier", effect.ID).Error; err != nil {
		t.Fatal(err)
	}
	if _, out, err := LockControlFrontier(ctx, tx, actor, original.Run.ID, 1); !errors.Is(err, kernel.ErrNotFound) || out.ID != "" {
		t.Fatalf("foreign effect returned: %+v %v", out, err)
	}
	if err := db.Exec("SELECT id FROM agent_kernel_effects FOR UPDATE NOWAIT").Error; err != nil {
		t.Fatal(err)
	}
	var unlocked []string
	if err := db.Raw("SELECT run_id FROM agent_kernel_runs ORDER BY run_id FOR UPDATE SKIP LOCKED").Scan(&unlocked).Error; err != nil || !slices.Equal(unlocked, []string{"foreign-actor", "foreign-tenant"}) {
		t.Fatalf("unlocked runs = %v %v", unlocked, err)
	}
	if err := tx.Rollback().Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("SELECT run_id FROM agent_kernel_runs FOR UPDATE NOWAIT").Error; err != nil {
		t.Fatal(err)
	}
}

func TestControlIdentityGuardIncludesErasedReservations(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	db, _ := openIsolatedRealPostgres(t, dsn)
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	tx := db.Begin()
	defer tx.Rollback()
	if used, err := HasRunIdentities(ctx, tx); err != nil || used {
		t.Fatalf("new database: %v %v", used, err)
	}
	if err := tx.Create(&models.KernelRunIdentityRecord{RunID: "erased", OwnerState: "positive"}).Error; err != nil {
		t.Fatal(err)
	}
	if used, err := HasRunIdentities(ctx, tx); err != nil || !used {
		t.Fatalf("permanent identity ignored: %v %v", used, err)
	}
}

func TestControlLocksRejectSQLite(t *testing.T) {
	tx := openKernelStoreTestDB(t).Begin()
	defer tx.Rollback()
	r := snapshotTestRecord("wrong-profile").Run
	if err := LockControlRuns(t.Context(), tx, r.Actor, map[string]kernel.Run{r.ID: r}); !errors.Is(err, gorm.ErrInvalidTransaction) {
		t.Fatalf("database without row locks accepted: %v", err)
	}
}
