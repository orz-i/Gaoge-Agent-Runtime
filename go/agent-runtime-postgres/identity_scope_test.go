package postgres

import (
	"errors"
	"fmt"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-postgres/models"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"gorm.io/gorm"
)

func TestPostgresFrozenIdentityPagesAndUnknown(t *testing.T) {
	db, _ := openIsolatedRealPostgres(t, requireRecoveryPostgres(t))
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	actor := kernel.ActorRef{TenantID: "one", ActorID: "alice"}
	owner := kernel.CreationOwner{Actor: actor, SessionID: "s", TurnID: "t", HostThreadKind: "host", HostThreadID: "thread", HostTurnKind: "host", HostTurnID: "admission"}
	makeDecision := func(id string, o kernel.CreationOwner) kernel.RunCreationDecision {
		return kernel.RunCreationDecision{RunID: id, Owner: o, Status: kernel.RunStatusFailed, Reason: "synthetic"}
	}
	repo := NewKernelStore(db)
	for i := 0; i < 3; i++ {
		d := makeDecision(fmt.Sprintf("target-%d", i), owner)
		got, e := repo.DecideBeforeCreate(ctx, d)
		if e != nil || got != d {
			t.Fatal(got, e)
		}
	}
	// Rows without a budget remain explicitly so, and never borrow today's account.
	changed := makeDecision("target-0", owner)
	changed.Owner.Actor.ActorID = "bob"
	if _, e := repo.DecideBeforeCreate(ctx, changed); !errors.Is(e, kernel.ErrConflict) {
		t.Fatal("mutated frozen owner accepted", e)
	}
	foreign := owner
	foreign.Actor.ActorID = "bob"
	d := makeDecision("elsewhere", foreign)
	if _, e := repo.DecideBeforeCreate(ctx, d); e != nil {
		t.Fatal(e)
	}
	// The indexed selection must not read these unrelated payloads or truncate the target.
	if e := db.Exec("INSERT INTO agent_kernel_run_identities(run_id,owner_state,tenant_id,actor_id,decision_json) SELECT 'other-'||i,'scoped','other','user', '{}' FROM generate_series(1,8193) i").Error; e != nil {
		t.Fatal(e)
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		page, e := ScopedCreationDecisions(ctx, tx, actor, "", 2)
		if e != nil || len(page) != 2 || page[0].RunID != "target-0" || page[1].RunID != "target-1" || page[0].Budget.ScopeID != "" {
			t.Fatalf("%+v %v", page, e)
		}
		last, e := ScopedCreationDecisions(ctx, tx, actor, page[1].RunID, 2)
		if e != nil || len(last) != 1 || last[0].RunID != "target-2" {
			t.Fatalf("%+v %v", last, e)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, e := repo.DecideBeforeCreate(ctx, makeDecision("unknown", kernel.CreationOwner{})); e != nil {
		t.Fatal(e)
	}
	if _, e := ScopedCreationDecisions(ctx, db, actor, "", 2); !errors.Is(e, kernel.ErrConflict) {
		t.Fatal("unknown origin must block", e)
	}
	original, e := repo.LoadCreationDecision(ctx, "target-0")
	if e != nil || original.Owner != owner {
		t.Fatal(original, e)
	}
	if e = db.Transaction(func(tx *gorm.DB) error {
		_, e := NewKernelStore(tx).DecideBeforeCreate(ctx, makeDecision("rollback", owner))
		if e != nil {
			t.Fatal(e)
		}
		return kernel.ErrConflict
	}); !errors.Is(e, kernel.ErrConflict) {
		t.Fatal(e)
	}
	var count int64
	if e = db.Model(&models.KernelRunIdentityRecord{}).Where("run_id=?", "rollback").Count(&count).Error; e != nil || count != 0 {
		t.Fatal(count, e)
	}
}
