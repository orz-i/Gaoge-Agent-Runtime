package postgres

import (
	"errors"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-postgres/models"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"gorm.io/gorm"
)

func TestRealPostgresActorScopeOwnsLocksAndEraseKeys(t *testing.T) {
	ctx := t.Context()
	db, _ := openIsolatedRealPostgres(t, requireRecoveryPostgres(t))
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
	actor := kernel.ActorRef{TenantID: "tenant", ActorID: "actor"}
	owner := kernel.CreationOwner{Actor: actor, SessionID: "session", TurnID: "turn", HostThreadKind: "conversation", HostThreadID: "thread", HostTurnKind: "host", HostTurnID: "admission"}
	owners := map[string]kernel.CreationOwner{owner.TurnID: owner}
	repo := NewKernelStore(db)
	for _, id := range []string{"wanted", "foreign", "sibling"} {
		a := actor
		turn := owner.TurnID
		if id == "foreign" {
			a.TenantID = "other"
			turn = "foreign-turn"
		}
		if id == "sibling" {
			a.ActorID = "other"
			turn = "sibling-turn"
		}
		row := models.KernelRunRecord{RunID: id, TenantID: a.TenantID, ActorID: a.ActorID, ThreadKind: owner.HostThreadKind, ThreadID: owner.HostThreadID, BudgetScopeID: turn, Status: "completed", Revision: 1, StateJSON: "{}"}
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&models.KernelRunIdentityRecord{RunID: id, OwnerState: "positive"}).Error; err != nil {
			t.Fatal(err)
		}
		ledger := budget.Ledger{ID: turn, Revision: 1, Runs: map[string]budget.RunBudget{id: {}}, FinishedRuns: map[string]bool{id: true}}
		if err := repo.SaveBudget(ctx, ledger, 0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := LockActorScope(ctx, db, actor, owners, true, nil); !errors.Is(err, gorm.ErrInvalidTransaction) {
		t.Fatalf("plain pool accepted: %v", err)
	}
	tx := db.Begin()
	defer tx.Rollback()
	scope, err := LockActorScope(ctx, tx, actor, owners, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(scope.Runs) != 1 || scope.Runs["wanted"].Actor != actor {
		t.Fatalf("wrong scope: %v", scope.Runs)
	}
	other := db.Begin()
	defer other.Rollback()
	if err := scope.Erase(ctx, other); !errors.Is(err, gorm.ErrInvalidTransaction) {
		t.Fatalf("accepted different transaction: %v", err)
	}
	// The same thread name in another tenant or actor must never be locked.
	for _, id := range []string{"foreign", "sibling"} {
		if err := other.Exec("SELECT run_id FROM agent_kernel_runs WHERE run_id=? FOR UPDATE NOWAIT", id).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := other.Exec("SELECT run_id FROM agent_kernel_runs WHERE run_id='wanted' FOR UPDATE NOWAIT").Error; err == nil {
		t.Fatal("selected run was not locked")
	}
	if err := other.Rollback().Error; err != nil {
		t.Fatal(err)
	}
	// Neither the consumer's copy of the result nor another transaction can
	// change the private keys captured during lock acquisition.
	scope.Runs["foreign"] = kernel.Run{ID: "foreign"}
	if err := scope.Erase(ctx, tx); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit().Error; err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"foreign", "sibling"} {
		if _, err := repo.Load(ctx, id); err != nil {
			t.Fatal(err)
		}
		if _, err := repo.LoadBudget(ctx, id+"-turn"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := repo.Load(ctx, "wanted"); !errors.Is(err, kernel.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := repo.LoadBudget(ctx, "turn"); !errors.Is(err, budget.ErrLedgerNotFound) {
		t.Fatal(err)
	}
}

func TestRealPostgresActorScopeRejectsUnattributedData(t *testing.T) {
	ctx := t.Context()
	db, _ := openIsolatedRealPostgres(t, requireRecoveryPostgres(t))
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
	actor := kernel.ActorRef{TenantID: "tenant", ActorID: "actor"}
	for _, orphan := range []any{
		&models.KernelEffectRecord{ID: "orphan", RunID: "none", Phase: "consumed", InputJSON: "{}"},
		&models.KernelStateHistoryRecord{RunID: "none", Stream: 1, Generation: 1, PayloadJSON: "{}"},
	} {
		err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Create(orphan).Error; err != nil {
				return err
			}
			_, err := LockActorScope(ctx, tx, actor, nil, true, nil)
			return err
		})
		if !errors.Is(err, kernel.ErrConflict) {
			t.Fatalf("orphan %T did not block: %v", orphan, err)
		}
	}
}
