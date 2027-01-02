package sqlite

import (
	"path/filepath"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite/profile"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite/profile/encrypted"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite/profile/testprofile"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/conformance"
)

// Both supported SQLite drivers must roll back a failed COMMIT before the
// next read can observe the attempted Effect. Test the actual deferred FK.
func TestEffectAdmissionCommitRollbackSQLite(t *testing.T) {
	var key [32]byte
	key[0] = 42
	for _, tc := range []struct {
		name string
		open profile.OpenConnection
	}{
		{"plain", nil}, {"encrypted", encrypted.WithKey(&key)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, e := CreateNewWith(t.Context(), filepath.Join(testprofile.Dir(t), "admission-commit.sqlite"), tc.open)
			if e != nil {
				t.Fatal(e)
			}
			t.Cleanup(func() { _ = s.Close() })
			for _, ddl := range []string{
				"CREATE TABLE admission_commit_parent(id TEXT PRIMARY KEY)",
				"CREATE TABLE admission_commit_probe(id TEXT REFERENCES admission_commit_parent(id) DEFERRABLE INITIALLY DEFERRED)",
				"CREATE TRIGGER admission_commit_fault AFTER INSERT ON runtime_effects BEGIN INSERT INTO admission_commit_probe VALUES(NEW.effect_id); END",
			} {
				if _, e = s.db.ExecContext(t.Context(), ddl); e != nil {
					t.Fatal(e)
				}
			}
			conformance.RunEffectAdmissionCommitRollback(t, s, func() {
				if _, e = s.db.ExecContext(t.Context(), "DROP TRIGGER admission_commit_fault"); e != nil {
					t.Fatal(e)
				}
			})
		})
	}
}

func TestSQLiteSuppressedEffectInsert(t *testing.T) {
	s, err := CreateNew(t.Context(), filepath.Join(testprofile.Dir(t), "suppressed.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if _, err = s.db.ExecContext(t.Context(), "CREATE TRIGGER suppress_effect BEFORE INSERT ON runtime_effects BEGIN SELECT RAISE(IGNORE); END"); err != nil {
		t.Fatal(err)
	}
	conformance.RunEffectAdmissionCommitRollback(t, s, func() {
		if _, err = s.db.ExecContext(t.Context(), "DROP TRIGGER suppress_effect"); err != nil {
			t.Fatal(err)
		}
	})
}
