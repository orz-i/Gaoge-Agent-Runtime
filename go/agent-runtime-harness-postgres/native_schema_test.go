package harnesspostgres_test

import (
	"database/sql"
	"errors"
	"testing"

	harnesspostgres "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness-postgres"
)

func TestHarnessNativeSchemaFollowsCallerTransaction(t *testing.T) {
	db := newHarnessDatabase(t)
	// Other modules may own tables in this same schema.
	if err := db.Exec("CREATE TABLE agent_kernel_runs (id TEXT PRIMARY KEY)").Error; err != nil {
		t.Fatal(err)
	}
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	if err := harnesspostgres.Migrate(tx); err != nil {
		t.Fatal(err)
	}
	if err := harnesspostgres.VerifyNativeSchema(tx); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback().Error; err != nil {
		t.Fatal(err)
	}
	if err := harnesspostgres.VerifyNativeSchema(db); !errors.Is(err, harnesspostgres.ErrUnsupportedSchema) {
		t.Fatalf("Harness initialization escaped caller rollback: %v", err)
	}
	if err := harnesspostgres.Migrate(db); err != nil {
		t.Fatal(err)
	}
	read := db.Begin(&sql.TxOptions{ReadOnly: true})
	if read.Error != nil {
		t.Fatal(read.Error)
	}
	defer read.Rollback()
	if err := harnesspostgres.VerifyNativeSchema(read); err != nil {
		t.Fatalf("verify read-only: %v", err)
	}
	if _, err := harnesspostgres.New(read); err != nil {
		t.Fatalf("reopen read-only: %v", err)
	}
}

func TestHarnessNativeSchemaRejectsBrokenKeysWithoutRepair(t *testing.T) {
	for name, ddl := range map[string][]string{
		"primary": {"ALTER TABLE agent_harness_items DROP CONSTRAINT agent_harness_items_pkey"},
		"unique":  {"DROP INDEX uk_harness_item_seq"},
		"root":    {"DROP INDEX uk_harness_invocation_root"},
		"root predicate": {
			"DROP INDEX uk_harness_invocation_root",
			"CREATE UNIQUE INDEX uk_harness_invocation_root ON agent_harness_invocations(turn_id) WHERE parent_item_id <> ''",
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, db := newStoreWithDB(t)
			for _, statement := range ddl {
				if err := db.Exec(statement).Error; err != nil {
					t.Fatal(err)
				}
			}
			if err := harnesspostgres.VerifyNativeSchema(db); !errors.Is(err, harnesspostgres.ErrUnsupportedSchema) {
				t.Fatalf("verified broken key: %v", err)
			}
			if err := harnesspostgres.Migrate(db); !errors.Is(err, harnesspostgres.ErrUnsupportedSchema) {
				t.Fatalf("migrated broken key: %v", err)
			}
			if err := harnesspostgres.VerifyNativeSchema(db); !errors.Is(err, harnesspostgres.ErrUnsupportedSchema) {
				t.Fatalf("migration repaired broken key: %v", err)
			}
		})
	}
}
