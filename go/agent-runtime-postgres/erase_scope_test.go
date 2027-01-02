package postgres

import (
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-postgres/models"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget/sqlledger"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func TestEraseTablesCoverKernelSchema(t *testing.T) {
	want := []EraseTableSpec{
		{"agent_kernel_events", "run_id"},
		{"agent_kernel_transition_outbox", "run_id"},
		{"agent_kernel_effects", "run_id"},
		{"agent_kernel_state_history", "run_id"},
		{"agent_run_relations", "child_run_id"},
		{"agent_runtime_budgets", "id"},
		{"agent_kernel_runs", "run_id"},
	}
	if got := EraseTables(); !slices.Equal(got, want) {
		t.Fatalf("erase order = %v, want %v", got, want)
	}
	retainedIdentityTables := RetainedTables()
	if !slices.Equal(retainedIdentityTables, []string{"agent_kernel_run_identities"}) {
		t.Fatalf("retained tables: %v", retainedIdentityTables)
	}
	remaining := make(map[string]bool)
	for _, model := range Models() {
		name := model.(schema.Tabler).TableName()
		if remaining[name] {
			t.Fatalf("duplicate model for %s", name)
		}
		remaining[name] = true
	}
	for _, name := range retainedIdentityTables {
		if !remaining[name] {
			t.Fatalf("missing permanent identity table %s", name)
		}
		delete(remaining, name)
	}
	for _, spec := range EraseTables() {
		if !remaining[spec.Table] {
			t.Fatalf("unknown, repeated or retained table %s", spec.Table)
		}
		delete(remaining, spec.Table)
	}
	if len(remaining) != 0 {
		t.Fatalf("tables without an erasure policy: %v", remaining)
	}
}

func TestEraseScopePreservesOtherRunsAndPermanentIdentities(t *testing.T) {
	ctx := t.Context()
	if err := new(ActorScope).Erase(ctx, nil); !errors.Is(err, gorm.ErrInvalidTransaction) {
		t.Fatalf("nil database = %v", err)
	}
	db := openKernelStoreTestDB(t)
	store := NewKernelStore(db)
	// Cross the two namespaces to catch accidental use of Run IDs for budgets.
	for _, id := range []string{"run-target", "budget-target"} {
		if _, err := store.Create(ctx, snapshotTestRecord(id), []kernel.EventDraft{{Type: "created", Wakeup: true}}); err != nil {
			t.Fatal(err)
		}
		for _, row := range []any{
			&models.KernelEffectRecord{ID: "effect-" + id, RunID: id, Kind: "model", Phase: "consumed", InputJSON: "{}", OutcomeJSON: "{}"},
			&models.KernelStateHistoryRecord{RunID: id, Stream: 1, Generation: 1, PayloadJSON: "{}"},
			&models.RunRelationRecord{ChildRunID: id, ParentRunID: "parent", OwnerNodeID: id},
			&sqlledger.Record{ID: id, Revision: 1, PayloadJSON: "{}"},
		} {
			if err := db.Create(row).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	erase := func(tx *gorm.DB) error { return eraseRows(ctx, tx, []string{"run-target"}, []string{"budget-target"}) }
	rollback := errors.New("caller rollback")
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := erase(tx); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	for _, spec := range EraseTables() {
		var count int64
		if err := db.Table(spec.Table).Count(&count).Error; err != nil || count != 2 {
			t.Fatalf("%s after rollback: rows=%d err=%v", spec.Table, count, err)
		}
	}
	if err := db.Transaction(func(tx *gorm.DB) error { return erase(tx) }); err != nil {
		t.Fatal(err)
	}
	for _, spec := range EraseTables() {
		want := "budget-target"
		if spec.Table == sqlledger.Table {
			want = "run-target"
		}
		var ids []string
		if err := db.Table(spec.Table).Pluck(spec.Column, &ids).Error; err != nil || !slices.Equal(ids, []string{want}) {
			t.Fatalf("%s remaining IDs = %v, want [%s], error = %v", spec.Table, ids, want, err)
		}
	}
	var identities []models.KernelRunIdentityRecord
	// Positive reservations keep only the Run ID and reservation marker; the
	// comparison of whole rows rejects retained tenant, actor or decision data.
	want := []models.KernelRunIdentityRecord{
		{RunID: "budget-target", OwnerState: "positive"},
		{RunID: "run-target", OwnerState: "positive"},
	}
	if err := db.Order("run_id").Find(&identities).Error; err != nil || !slices.Equal(identities, want) {
		t.Fatalf("retained identities = %v, error = %v", identities, err)
	}
	if _, err := store.Create(ctx, snapshotTestRecord("run-target"), nil); !errors.Is(err, kernel.ErrAlreadyExists) {
		t.Fatalf("reusing erased Run ID = %v", err)
	}
}

func TestRealPostgresEraseScopeAcrossParameterBudget(t *testing.T) {
	db, _ := openIsolatedRealPostgres(t, requireRecoveryPostgres(t))
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	// More than PostgreSQL's maximum bind count, including retained unrelated
	// rows, a child relation and a budget deliberately at the end of the input.
	ids := make([]string, 65536)
	for i := range ids {
		ids[i] = fmt.Sprintf("synthetic-%05d", i)
	}
	last := ids[len(ids)-1]
	st := NewKernelStore(db)
	for _, id := range []string{ids[0], last, "other-tenant"} {
		r := snapshotTestRecord(id)
		if id == "other-tenant" {
			r.Run.Actor.TenantID = "elsewhere"
		}
		if _, e := st.Create(ctx, r, []kernel.EventDraft{{Type: "created", Wakeup: true}}); e != nil {
			t.Fatal(e)
		}
		if e := db.Create(&sqlledger.Record{ID: id, Revision: 1, PayloadJSON: "{}"}).Error; e != nil {
			t.Fatal(e)
		}
	}
	if e := db.Create(&models.RunRelationRecord{ChildRunID: last, ParentRunID: ids[0], OwnerNodeID: "slot"}).Error; e != nil {
		t.Fatal(e)
	}
	// Force the last budget delete to fail using a real FK; earlier batches and
	// earlier tables must remain visible once the caller's transaction aborts.
	if e := db.Exec("CREATE TABLE erase_guard (id text PRIMARY KEY REFERENCES agent_runtime_budgets(id))").Error; e != nil {
		t.Fatal(e)
	}
	if e := db.Exec("INSERT INTO erase_guard(id) VALUES (?)", last).Error; e != nil {
		t.Fatal(e)
	}
	erase := func(tx *gorm.DB) error {
		return eraseRows(ctx, tx, ids, ids)
	}
	if e := db.Transaction(erase); e == nil {
		t.Fatal("lost late write failure")
	}
	count := func(table string, want int64) {
		t.Helper()
		var n int64
		if e := db.Table(table).Count(&n).Error; e != nil || n != want {
			t.Fatalf("%s = %d, want %d: %v", table, n, want, e)
		}
	}
	for _, table := range []string{"agent_kernel_runs", "agent_kernel_events", "agent_kernel_transition_outbox", sqlledger.Table} {
		count(table, 3)
	}
	count("agent_run_relations", 1)
	if e := db.Exec("DELETE FROM erase_guard").Error; e != nil {
		t.Fatal(e)
	}
	if e := db.Transaction(erase); e != nil {
		t.Fatal(e)
	}
	for _, table := range []string{"agent_kernel_runs", "agent_kernel_events", "agent_kernel_transition_outbox", sqlledger.Table} {
		count(table, 1)
	}
	count("agent_run_relations", 0)
	count("agent_kernel_run_identities", 3)
	if _, e := st.Load(ctx, "other-tenant"); e != nil {
		t.Fatal(e)
	}
	if _, e := st.Create(ctx, snapshotTestRecord(last), nil); !errors.Is(e, kernel.ErrAlreadyExists) {
		t.Fatal("erased ID reused", e)
	}
}

// Permanent reservations may carry no unreviewed columns.
func TestRetainedIdentitySchema(t *testing.T) {
	parsed, err := schema.Parse(&models.KernelRunIdentityRecord{}, &sync.Map{}, schema.NamingStrategy{})
	if err != nil {
		t.Fatal(err)
	}
	cols := slices.Clone(parsed.DBNames)
	slices.Sort(cols)
	if !slices.Equal(cols, []string{"actor_id", "decision_json", "owner_state", "run_id", "tenant_id"}) {
		t.Fatalf("unreviewed permanent identity columns: %v", cols)
	}
}
