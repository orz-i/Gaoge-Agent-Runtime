package continuatione2e

import (
	"errors"
	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	harnesspostgres "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness-postgres"
	postgres "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-postgres"
	"gorm.io/gorm"
	"os"
	"strings"
	"testing"
)

func TestRealPostgresRetiredHostBudgetTableRefusesProfile(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	db, _ := isolatedPostgresDatabase(t, dsn)
	if err := harnesspostgres.Migrate(db); err != nil {
		t.Fatal(err)
	}
	checkNativeBudgetCutover(t, db)
}

func checkNativeBudgetCutover(t *testing.T, db *gorm.DB) {
	t.Helper()
	// A combined native Runtime and Harness profile must open successfully.
	if err := postgres.Migrate(db); err != nil {
		t.Fatal(err)
	}
	if !db.Migrator().HasTable("agent_runtime_budgets") {
		t.Fatal("native ledger missing")
	}
	if _, err := harnesspostgres.New(db); err != nil {
		t.Fatal(err)
	}

	if db.Migrator().HasTable("agent_harness_budgets") {
		t.Fatal("fresh Host profile creates duplicate accounting table")
	}
	if err := db.Exec("CREATE TABLE agent_harness_budgets (id text PRIMARY KEY, revision integer, payload_json text)").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO agent_harness_budgets VALUES ('original', 1, '{}')").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := harnesspostgres.New(db); !errors.Is(err, harness.ErrConflict) {
		t.Fatalf("old profile reopened: %v", err)
	}
	if err := harnesspostgres.Migrate(db); !errors.Is(err, harness.ErrConflict) {
		t.Fatalf("old profile migrated: %v", err)
	}
	if err := postgres.Migrate(db); !errors.Is(err, postgres.ErrUnsupportedSchema) {
		t.Fatalf("Kernel accepted retired Host ledger: %v", err)
	}

	var n int64
	if err := db.Table("agent_harness_budgets").Count(&n).Error; err != nil || n != 1 {
		t.Fatalf("old ledger changed: count=%d err=%v", n, err)
	}
}
