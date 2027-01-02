package postgres

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

func TestRealPostgresNativeSchemaReadOnly(t *testing.T) {
	db, _ := openIsolatedRealPostgres(t, requireRecoveryPostgres(t))
	if err := VerifyNativeSchema(db); !errors.Is(err, ErrUnsupportedSchema) {
		t.Fatalf("uninitialized schema: %v", err)
	}
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
	if !db.Migrator().HasConstraint("agent_kernel_effects", fmt.Sprintf("agent_kernel_effects_v%d_phase", SchemaVersion())) {
		t.Fatal("schema version and profile marker disagree")
	}
	if err := db.Exec("INSERT INTO agent_kernel_run_identities(run_id,owner_state,decision_json) VALUES('sentinel','positive','')").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error { return VerifyNativeSchema(tx) }, &sql.TxOptions{ReadOnly: true}); err != nil {
		t.Fatalf("valid schema in read-only transaction: %v", err)
	}
	// Changes are test-only, uncommitted and rolled back in independent cases.
	// Verify twice and compare structural/row snapshots to detect any repair.
	other := "p11_other_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	cases := map[string][]string{
		"missing_actor":                   {"ALTER TABLE agent_kernel_run_identities DROP COLUMN actor_id CASCADE"},
		"identity_type":                   {"ALTER TABLE agent_kernel_run_identities ALTER COLUMN tenant_id TYPE varchar(255)"},
		"missing_default":                 {"ALTER TABLE agent_kernel_run_identities ALTER COLUMN owner_state DROP DEFAULT"},
		"nullable":                        {"ALTER TABLE agent_kernel_run_identities ALTER COLUMN actor_id DROP NOT NULL"},
		"missing_pk":                      {"ALTER TABLE agent_kernel_run_identities DROP CONSTRAINT agent_kernel_run_identities_pkey"},
		"deferrable_pk":                   {"ALTER TABLE agent_kernel_run_identities DROP CONSTRAINT agent_kernel_run_identities_pkey", "ALTER TABLE agent_kernel_run_identities ADD PRIMARY KEY (run_id) DEFERRABLE INITIALLY IMMEDIATE"},
		"deferrable_unique":               {"ALTER TABLE agent_kernel_run_identities ADD UNIQUE (tenant_id, actor_id, run_id) DEFERRABLE INITIALLY DEFERRED"},
		"deferrable_exclusion":            {"ALTER TABLE agent_kernel_run_identities ADD EXCLUDE USING btree (run_id WITH =) DEFERRABLE"},
		"check_missing":                   {"ALTER TABLE agent_kernel_run_identities DROP CONSTRAINT ck_kernel_identity_state"},
		"weak_check":                      {"ALTER TABLE agent_kernel_run_identities DROP CONSTRAINT ck_kernel_identity_state", "ALTER TABLE agent_kernel_run_identities ADD CONSTRAINT ck_kernel_identity_state CHECK(run_id <> '')"},
		"unvalidated":                     {"ALTER TABLE agent_kernel_run_identities DROP CONSTRAINT ck_kernel_identity_state", "ALTER TABLE agent_kernel_run_identities ADD CONSTRAINT ck_kernel_identity_state CHECK(run_id <> '') NOT VALID"},
		"missing_scope_index":             {"DROP INDEX idx_kernel_identity_scope"},
		"misordered_scope_index":          {"DROP INDEX idx_kernel_identity_scope", "CREATE INDEX idx_kernel_identity_scope ON agent_kernel_run_identities(actor_id,tenant_id,owner_state,run_id)"},
		"partial_scope_index":             {"DROP INDEX idx_kernel_identity_scope", "CREATE INDEX idx_kernel_identity_scope ON agent_kernel_run_identities(owner_state,tenant_id,actor_id,run_id) WHERE actor_id <> ''"},
		"missing_input":                   {"ALTER TABLE agent_kernel_effects DROP COLUMN input_json"},
		"effect_version_mismatch":         {"ALTER TABLE agent_kernel_effects RENAME CONSTRAINT agent_kernel_effects_v18_phase TO agent_kernel_effects_v17_phase"},
		"phase_check_missing":             {"ALTER TABLE agent_kernel_effects DROP CONSTRAINT agent_kernel_effects_v18_phase"},
		"run_budget_scope_missing":        {"ALTER TABLE agent_kernel_runs DROP COLUMN budget_scope_id"},
		"run_history_key_missing":         {"ALTER TABLE agent_kernel_state_history DROP CONSTRAINT agent_kernel_state_history_pkey"},
		"outbox_key_nonunique":            {"DROP INDEX idx_agent_kernel_transition_revision", "CREATE INDEX idx_agent_kernel_transition_revision ON agent_kernel_transition_outbox(run_id,revision)"},
		"run_relation_key_missing":        {"DROP INDEX idx_agent_run_relations_owner"},
		"event_data_missing":              {"ALTER TABLE agent_kernel_events DROP COLUMN data_json"},
		"budget_revision_missing":         {"ALTER TABLE agent_runtime_budgets DROP COLUMN revision"},
		"execution_epoch_missing_default": {"ALTER TABLE agent_kernel_runs ALTER COLUMN execution_epoch DROP DEFAULT"},
		"run_frontier_missing":            {"ALTER TABLE agent_kernel_runs DROP COLUMN frontier"},
		"moved_identity":                  {"CREATE SCHEMA " + other, "ALTER TABLE agent_kernel_run_identities SET SCHEMA " + other, "SELECT set_config('search_path',current_schema()||',' ||?,true)"},
	}
	rollback := errors.New("rollback fixture")
	for name, stmts := range cases {
		t.Run(name, func(t *testing.T) {
			err := db.Transaction(func(tx *gorm.DB) error {
				for _, stmt := range stmts {
					var args []any
					if strings.Contains(stmt, "?") {
						args = []any{other}
					}
					if err := tx.Exec(stmt, args...).Error; err != nil {
						return err
					}
				}
				snap := func() (string, error) {
					var val string
					err := tx.Raw(`SELECT concat_ws('|',
   (SELECT string_agg(relname,',' ORDER BY relname) FROM pg_catalog.pg_class WHERE relnamespace=current_schema()::regnamespace),
   (SELECT string_agg(conname||pg_catalog.pg_get_constraintdef(oid),',' ORDER BY conname) FROM pg_catalog.pg_constraint WHERE connamespace=current_schema()::regnamespace),
   (SELECT string_agg(table_name||':'||column_name,',' ORDER BY table_name,ordinal_position) FROM information_schema.columns WHERE table_schema=current_schema()))`).Row().Scan(&val)
					return val, err
				}
				before, e := snap()
				if e != nil {
					return e
				}
				for i := 0; i < 2; i++ {
					if err := VerifyNativeSchema(tx); !errors.Is(err, ErrUnsupportedSchema) {
						return fmt.Errorf("defect was not classified: %w", err)
					}
				}
				if err := Migrate(tx); !errors.Is(err, ErrUnsupportedSchema) {
					return fmt.Errorf("migration accepted drift: %w", err)
				}
				after, e := snap()
				if e != nil {
					return e
				}
				if after != before {
					return errors.New("schema mutated during verification")
				}
				sentinelTable := "agent_kernel_run_identities"
				if name == "moved_identity" {
					sentinelTable = other + "." + sentinelTable
				}
				var n int64
				if e = tx.Table(sentinelTable).Where("run_id=?", "sentinel").Count(&n).Error; e != nil {
					return e
				}
				if n != 1 {
					return fmt.Errorf("sentinel count: %d", n)
				}
				return rollback
			})
			if !errors.Is(err, rollback) {
				t.Fatal(err)
			}
		})
	}
}
