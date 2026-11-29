package harnesspostgres_test

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	harnesspostgres "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness-postgres"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness/conformance"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/runrelation"
	"gorm.io/gorm"
)

type externalAdmissionFixture struct {
	harness.Store
	relations *runrelation.Registry
}

func (s *externalAdmissionFixture) setGenerationRelations(r *runrelation.Registry) { s.relations = r }

// Original native observations authorize terminal/retry; the independent
// external Handoff grant still fences every consumer on global corruption.
func pr103SQLGlobalPhysicalAdmission(t *testing.T, db *gorm.DB, operation string, corrupted bool) {
	t.Helper()
	store := pr103SQLBacking(t, db)
	fixture := &externalAdmissionFixture{Store: store}
	r, _, _, _, req := newGenerationHarnessBackend(t, "memory", &generationModel{continueFirst: true}, func(generationStore) generationStore { return fixture })
	req.Config.SharedBudget = nil
	first, err := r.StartAgentTurn(t.Context(), req)
	root, ok := harness.TopLevelInvocation(first)
	if err != nil || !ok || first.Turn.Status != harness.TurnRunning {
		t.Fatalf("original native root: %+v %v", first.Turn, err)
	}
	child := conformance.ExternalHandoffInvocation(t, store, root, "sql-global-external")
	if _, err := fixture.relations.Ensure(t.Context(), runrelation.Draft{ParentRunID: root.ExecutionRefID, ChildRunID: child.ExecutionRefID, Kind: runrelation.KindDelegation, OwnerNodeID: "sql-global-external"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	grant, created, err := store.AppendItem(t.Context(), harness.Item{
		ID: "hdispatch_original_store_global_admission", TurnID: root.TurnID,
		Kind: harness.ItemDiagnostic, Status: harness.ItemStarted,
		InvocationID: child.ID, RunID: child.ExecutionRefID,
		ParentItemID: harness.ExecutionDispatchParentItemID,
		Payload:      json.RawMessage(`{"phase":"handoff-start","physicalRunID":"` + child.ExecutionRefID + `"}`), CreatedAt: now, UpdatedAt: now,
	})
	if err != nil || !created {
		t.Fatalf("original external grant: created=%v err=%v", created, err)
	}
	_, created, err = store.AppendItem(t.Context(), harness.Item{
		ID: sqlProofFactID("hdispatchdone", grant.ID), TurnID: root.TurnID,
		Kind: harness.ItemDiagnostic, Status: harness.ItemCompleted,
		InvocationID: child.ID, RunID: child.ExecutionRefID, ParentItemID: grant.ID,
		Payload: json.RawMessage(`{"boundary":"physical_dispatch_rejected"}`), CreatedAt: now, UpdatedAt: now,
	})
	if err != nil || !created {
		t.Fatalf("external pre-send rejection: created=%v err=%v", created, err)
	}
	complete, err := store.ListItemChildren(t.Context(), grant.ID, harness.ItemChildProofAll)
	if boundary, valid := harness.VerifiedExecutionDispatchReceipt(grant, complete); err != nil || !valid || boundary != "physical_dispatch_rejected" {
		t.Fatalf("canonical external receipt: %q %v %v", boundary, valid, err)
	}
	if operation == "retry" {
		stopped, err := r.Cancel(t.Context(), root.TurnID, "close native original")
		if err != nil || stopped.Turn.Status != harness.TurnCancelled {
			t.Fatalf("baseline native terminal projection: %+v %v", stopped.Turn, err)
		}
	}
	if corrupted {
		if err := db.Exec(`INSERT INTO agent_harness_items
			(id,turn_id,seq,kind,status,run_id,invocation_id,parent_item_id,payload_json,created_at,updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
			"legacy_other_turn_second_physical_receipt", "legacy-foreign-turn", 2,
			string(harness.ItemArtifact), string(harness.ItemCompleted), "other-run", "other-invocation", grant.ID, "{}", now, now).Error; err != nil {
			t.Fatal(err)
		}
		complete, err := store.ListItemChildren(t.Context(), grant.ID, harness.ItemChildProofAll)
		if err != nil || len(complete) != 2 {
			t.Fatalf("global parent index hid foreign sibling: %d %v", len(complete), err)
		}
		if _, valid := harness.VerifiedExecutionDispatchReceipt(grant, complete); valid {
			t.Fatal("foreign sibling settled the actual external grant")
		}
	}
	switch operation {
	case "new-physical-grant":
		next := grant
		next.ID = "hdispatch_next_external_start"
		_, fresh, err := store.AppendItem(t.Context(), next)
		if corrupted {
			if !errors.Is(err, harness.ErrConflict) || fresh {
				t.Fatalf("contradiction allowed external send: fresh=%v err=%v", fresh, err)
			}
		} else if err != nil || !fresh {
			t.Fatalf("exact pre-send rejection did not reopen external admission: fresh=%v err=%v", fresh, err)
		}
	case "retry":
		next, err := r.RetryInvocation(t.Context(), root.ID)
		if corrupted {
			if !errors.Is(err, harness.ErrConflict) {
				t.Fatalf("Retry ignored global external contradiction: %v", err)
			}
			unchanged, e := store.GetInvocation(t.Context(), root.ID)
			if e != nil || unchanged.Attempt != root.Attempt || unchanged.ExecutionRefID != root.ExecutionRefID {
				t.Fatalf("rejected Retry rotated original: %+v %v", unchanged, e)
			}
		} else {
			retried, ok := harness.TopLevelInvocation(next)
			if err != nil || !ok || retried.Attempt != root.Attempt+1 || retried.ExecutionRefID == root.ExecutionRefID {
				t.Fatalf("verified native Retry denied: %+v %v", retried, err)
			}
		}
	case "terminal-invocation", "terminal-turn":
		next, err := r.Cancel(t.Context(), root.TurnID, "native terminal projection")
		if corrupted {
			if !errors.Is(err, harness.ErrConflict) {
				t.Fatalf("native projection ignored global external contradiction: %v", err)
			}
			turn, e := store.GetTurn(t.Context(), root.TurnID)
			if e != nil || turn.Status == harness.TurnCancelled {
				t.Fatalf("contradictory external effect disappeared from terminal Turn: %+v %v", turn, e)
			}
		} else if err != nil || next.Turn.Status != harness.TurnCancelled {
			t.Fatalf("verified native terminal projection denied: %+v %v", next.Turn, err)
		}
	default:
		t.Fatalf("unknown physical admission operation %q", operation)
	}
}

func TestSQLGlobalOriginalDispatchAdmissionMatrix(t *testing.T) {
	for _, operation := range []string{"retry", "new-physical-grant", "terminal-invocation", "terminal-turn"} {
		t.Run(operation, func(t *testing.T) {
			for _, corruption := range []bool{false, true} {
				title := "valid-original"
				if corruption {
					title = "foreign-turn-contradiction"
				}
				t.Run(title, func(t *testing.T) {
					_, db := newStoreWithDB(t)
					pr103SQLGlobalPhysicalAdmission(t, db, operation, corruption)
				})
			}
		})
	}
}

func TestRealPostgresGlobalOriginalDispatchAdmissionMatrix(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	for _, operation := range []string{"retry", "new-physical-grant", "terminal-invocation", "terminal-turn"} {
		t.Run(operation, func(t *testing.T) {
			for _, corruption := range []bool{false, true} {
				title := "valid-original"
				if corruption {
					title = "foreign-turn-contradiction"
				}
				t.Run(title, func(t *testing.T) {
					db, _ := openIsolatedHarnessPostgres(t, dsn)
					if err := harnesspostgres.Migrate(db); err != nil {
						t.Fatal(err)
					}
					pr103SQLGlobalPhysicalAdmission(t, db, operation, corruption)
				})
			}
		})
	}
}
