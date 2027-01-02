package postgres

import (
	"os"
	"strings"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/conformance"
)

// The statement succeeds but the deferred foreign key makes PostgreSQL
// reject COMMIT. A rolled-back original Effect cannot authorize dispatch.
func TestRealPostgresEffectAdmissionCommitRollback(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN not configured")
	}
	db, _ := openIsolatedRealPostgres(t, dsn)
	if e := Migrate(db); e != nil {
		t.Fatal(e)
	}
	for _, ddl := range []string{
		"CREATE TABLE admission_commit_parent(id text PRIMARY KEY)",
		"CREATE TABLE admission_commit_probe(id text REFERENCES admission_commit_parent(id) DEFERRABLE INITIALLY DEFERRED)",
		"CREATE FUNCTION admission_commit_fault() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN INSERT INTO admission_commit_probe VALUES(NEW.id); RETURN NEW; END; $$",
		"CREATE TRIGGER admission_commit_fault AFTER INSERT ON agent_kernel_effects FOR EACH ROW EXECUTE FUNCTION admission_commit_fault()",
	} {
		if e := db.Exec(ddl).Error; e != nil {
			t.Fatal(e)
		}
	}
	conformance.RunEffectAdmissionCommitRollback(t, NewKernelStore(db), func() {
		if e := db.Exec("DROP TRIGGER admission_commit_fault ON agent_kernel_effects").Error; e != nil {
			t.Fatal(e)
		}
	})
}

func TestRealPostgresSuppressedEffectInsert(t *testing.T) {
	db, _ := openIsolatedRealPostgres(t, requireRecoveryPostgres(t))
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		"CREATE FUNCTION suppress_effect() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NULL; END; $$",
		"CREATE TRIGGER suppress_effect BEFORE INSERT ON agent_kernel_effects FOR EACH ROW EXECUTE FUNCTION suppress_effect()",
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	conformance.RunEffectAdmissionCommitRollback(t, NewKernelStore(db), func() {
		if err := db.Exec("DROP TRIGGER suppress_effect ON agent_kernel_effects").Error; err != nil {
			t.Fatal(err)
		}
	})
}
