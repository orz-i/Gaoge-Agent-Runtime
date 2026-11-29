package postgres

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"gorm.io/gorm"
)

func TestNativeLeaseOnlyPreservesRunProjectionGORM(t *testing.T) {
	runNativeLeaseOnlyPreservesRunProjection(t, openKernelStoreTestDB(t))
}

func TestRealPostgresNativeLeaseOnlyPreservesRunProjection(t *testing.T) {
	db, _ := openIsolatedRealPostgres(t, requireRecoveryPostgres(t))
	if e := Migrate(db); e != nil {
		t.Fatal(e)
	}
	runNativeLeaseOnlyPreservesRunProjection(t, db)
}

func runNativeLeaseOnlyPreservesRunProjection(t *testing.T, db *gorm.DB) {
	t.Helper()
	rt, err := kernel.New(kernel.Dependencies{Store: NewKernelStore(db)})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	original, err := rt.Create(ctx, kernel.CreateRequest{
		ID: "lease-projection", Kind: "agent", Goal: "lease-only", State: json.RawMessage(`{}`), ExecutionRequired: true,
		Actor: kernel.ActorRef{TenantID: "t", ActorID: "a"}, Thread: kernel.ThreadRef{Kind: "thread", ID: "one"},
	})
	if err != nil {
		t.Fatal(err)
	}
	same := func() {
		t.Helper()
		current, err := rt.Load(ctx, original.Run.ID)
		if err != nil || !reflect.DeepEqual(current, original) {
			t.Fatalf("lease changed Run projection: before=%#v after=%#v err=%v", original, current, err)
		}
	}
	lease, err := rt.AcquireExecution(ctx, kernel.ExecutionAcquireRequest{RunID: original.Run.ID, OwnerID: "owner", LeaseDuration: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	same()
	lease, err = rt.RenewExecution(ctx, kernel.ExecutionRenewRequest{Lease: lease, LeaseDuration: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	same()
	if err = rt.ReleaseExecution(ctx, lease); err != nil {
		t.Fatal(err)
	}
	same()
}
