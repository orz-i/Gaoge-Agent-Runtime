package postgres

import (
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-postgres/models"
	"gorm.io/gorm"
)

func verifyRetiredKernelProfiles(t *testing.T, db *gorm.DB) {
	for _, table := range []string{
		"agent_harness_budgets", "agent_kernel_child_effect_grants", "agent_kernel_grant_identities",
		"agent_kernel_owned_retirements", "agent_kernel_managed_transfers", "agent_kernel_managed_authority",
		"agent_kernel_managed_history", "agent_kernel_effect_owners",
	} {
		t.Run(table, func(t *testing.T) {
			if err := db.Exec("CREATE TABLE " + table + " (identity text PRIMARY KEY, payload text NOT NULL)").Error; err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := db.Exec("DROP TABLE " + table).Error; err != nil {
					t.Error(err)
				}
			}()
			for id, payload := range map[string]string{"unknown": `{"unknown":"retain"}`, "empty-terminal": `{"Terminal":null}`, "terminal": `{"Terminal":{"Run":{"ID":"original"}}}`} {
				if err := db.Exec("INSERT INTO "+table+" VALUES (?,?)", id, payload).Error; err != nil {
					t.Fatal(err)
				}
				if err := Migrate(db); !errors.Is(err, ErrUnsupportedSchema) {
					t.Fatalf("retired schema accepted: %v", err)
				}
				var original string
				if err := db.Raw("SELECT payload FROM "+table+" WHERE identity=?", id).Scan(&original).Error; err != nil || original != payload {
					t.Fatalf("original fact changed: %q %v", original, err)
				}
			}
		})
	}

	row := models.KernelEffectRecord{ID: "original", RunID: "child", Kind: "model", Phase: "pending", InputJSON: `{"request":"original"}`}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
	var observed models.KernelEffectRecord
	if err := db.First(&observed, "id=?", row.ID).Error; err != nil || observed != row {
		t.Fatalf("current Effect changed during repeated initialization: %+v %v", observed, err)
	}

	if err := db.Migrator().DropTable(&models.KernelStateHistoryRecord{}); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(db); !errors.Is(err, ErrUnsupportedSchema) || db.Migrator().HasTable(&models.KernelStateHistoryRecord{}) {
		t.Fatalf("incomplete Run profile was upgraded: %v", err)
	}
	if err := db.First(&observed, "id=?", row.ID).Error; err != nil || observed != row {
		t.Fatalf("rejecting an incomplete profile changed the original Effect: %+v %v", observed, err)
	}
	if err := db.AutoMigrate(&models.KernelStateHistoryRecord{}); err != nil {
		t.Fatal(err)
	}

	if err := db.Migrator().DropTable(&models.KernelEffectRecord{}); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(db); !errors.Is(err, ErrUnsupportedSchema) || db.Migrator().HasTable(&models.KernelEffectRecord{}) {
		t.Fatalf("Run profile without its Effect table was upgraded: %v", err)
	}

	// Earlier cohorts had the same columns but used different Tool evidence.
	for _, version := range []int{16, 17} {
		t.Run(fmt.Sprintf("operation-evidence-v%d", version), func(t *testing.T) {
			verifyEarlyKernelEffectProfile(t, db, version)
		})
	}

	// Historical writers used the same table name with a different identity.
	if err := db.Exec("CREATE TABLE agent_kernel_effects (grant_id text PRIMARY KEY, payload text NOT NULL)").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO agent_kernel_effects VALUES (?,?)", "original", `{"outcome":"unknown"}`).Error; err != nil {
		t.Fatal(err)
	}
	if err := Migrate(db); !errors.Is(err, ErrUnsupportedSchema) {
		t.Fatalf("old Effect shape admitted: %v", err)
	}
	var original string
	if err := db.Raw("SELECT payload FROM agent_kernel_effects WHERE grant_id=?", "original").Scan(&original).Error; err != nil ||
		original != `{"outcome":"unknown"}` || db.Migrator().HasColumn(&models.KernelEffectRecord{}, "InputJSON") {
		t.Fatalf("old Effect table changed: %q %v", original, err)
	}
}

func verifyEarlyKernelEffectProfile(t *testing.T, db *gorm.DB, version int) {
	t.Helper()
	marker := fmt.Sprintf("agent_kernel_effects_v%d_phase", version)
	if err := db.Exec(fmt.Sprintf(`CREATE TABLE agent_kernel_effects (
		id varchar(160) PRIMARY KEY, run_id varchar(64) NOT NULL, kind varchar(32) NOT NULL,
		phase varchar(32) NOT NULL, input_json text NOT NULL, outcome_json text NOT NULL DEFAULT '',
		CONSTRAINT %s CHECK (phase IN ('pending','recorded','consumed'))
	)`, marker)).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Migrator().DropTable(&models.KernelEffectRecord{}); err != nil {
			t.Error(err)
		}
	})
	row := models.KernelEffectRecord{ID: "tool:child:call", RunID: "child", Kind: "tool", Phase: "recorded",
		InputJSON: `{"Call":{"ID":"call"}}`, OutcomeJSON: `{"Result":{"Output":"original"}}`}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	if err := Migrate(db); !errors.Is(err, ErrUnsupportedSchema) {
		t.Fatalf("early operation evidence was accepted: %v", err)
	}
	var observed models.KernelEffectRecord
	if err := db.First(&observed, "id=?", row.ID).Error; err != nil || observed != row ||
		!db.Migrator().HasConstraint(&models.KernelEffectRecord{}, marker) ||
		db.Migrator().HasConstraint(&models.KernelEffectRecord{}, "agent_kernel_effects_v18_phase") {
		t.Fatalf("rejected profile changed the old Effect or schema: %+v %v", observed, err)
	}
}

func TestPostgresProfileRejectsSQLite(t *testing.T) {
	db := openKernelStoreTestDB(t)
	for _, check := range []func(*gorm.DB) error{Migrate, VerifyNativeSchema} {
		if err := check(db); !errors.Is(err, ErrUnsupportedSchema) {
			t.Fatalf("SQLite dialect admitted: %v", err)
		}
	}
}

func TestRealPostgresRetiredKernelProfiles(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN not configured")
	}
	db, _ := openIsolatedRealPostgres(t, dsn)
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
	verifyRetiredKernelProfiles(t, db)
}
