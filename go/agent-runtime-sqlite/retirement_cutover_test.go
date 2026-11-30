package sqlite

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite/profile/testprofile"
)

func TestLegacyEffectProfilesRefusedWithoutWrites(t *testing.T) {
	for version := 1; version < schemaVersion; version++ {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			path := filepath.Join(testprofile.Dir(t), "legacy.sqlite")
			raw, e := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
			if e != nil {
				t.Fatal(e)
			}
			if _, e = raw.Exec(`CREATE TABLE runtime_child_effect_grants(grant_id TEXT, parent_run_id TEXT, child_run_id TEXT, settled_revision INTEGER, payload_json TEXT);
    INSERT INTO runtime_child_effect_grants VALUES('original','parent','child',1,'{"unknown":"retained"}');
    CREATE TABLE runtime_owned_retirements(grant_id TEXT,phase TEXT,payload_json TEXT);
    INSERT INTO runtime_owned_retirements VALUES('original','RETIRED','{"receipt":"original"}');
    CREATE TABLE runtime_grant_identities(grant_id TEXT,run_id TEXT);
    INSERT INTO runtime_grant_identities VALUES('original','child');` + fmt.Sprintf("PRAGMA user_version=%d", version)); e != nil {
				t.Fatal(e)
			}
			if e = raw.Close(); e != nil {
				t.Fatal(e)
			}
			if e = os.Chmod(path, 0600); e != nil {
				t.Fatal(e)
			}
			before, e := os.ReadFile(path)
			if e != nil {
				t.Fatal(e)
			}
			if opened, e := OpenExisting(t.Context(), path); !errors.Is(e, ErrUnsupportedSchema) {
				if opened != nil {
					_ = opened.Close()
				}
				t.Fatalf("old profile admitted: %v", e)
			}
			after, e := os.ReadFile(path)
			if e != nil || string(before) != string(after) {
				t.Fatalf("old bytes changed: %v", e)
			}
		})
	}
}

func TestEarlyOperationEvidenceProfileRefusedWithoutWrites(t *testing.T) {
	for _, version := range []int{16, 17} {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			verifyEarlyOperationEvidenceProfile(t, version)
		})
	}
}

func verifyEarlyOperationEvidenceProfile(t *testing.T, version int) {
	t.Helper()
	path := filepath.Join(testprofile.Dir(t), "early-operation-evidence.sqlite")
	raw, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	for _, ddl := range schemaDDL {
		if _, err := raw.Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := raw.Exec(fmt.Sprintf("PRAGMA user_version=%d;", version) + `
		INSERT INTO runtime_runs(run_id,scope_id,kind,status,revision,run_json,state_json)
		VALUES('root','scope','agent','running',1,'{}','{}');
		INSERT INTO runtime_effects(effect_id,run_id,kind,phase,input_json,outcome_json)
		VALUES('tool:root:call','root','tool','recorded','{"Call":{"ID":"call"}}','{"Result":{"Output":"original"}}');`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := OpenExisting(t.Context(), path)
	if !errors.Is(err, ErrUnsupportedSchema) {
		if opened != nil {
			_ = opened.Close()
		}
		t.Fatalf("early operation evidence was accepted: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(before) != string(after) {
		t.Fatalf("old profile bytes changed: %v", err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("rejected profile changed its journal: %s, %v", suffix, err)
		}
	}
}

func TestRetiredManagedTerminalWireRefusedWithoutWrites(t *testing.T) {
	for _, payload := range []string{`{"Terminal":null}`, `{"Terminal":{"Run":{"ID":"original"}}}`} {
		path := filepath.Join(testprofile.Dir(t), "retired-managed.sqlite")
		s, err := CreateNew(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		if err = s.Close(); err != nil {
			t.Fatal(err)
		}
		raw, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = raw.Exec(`CREATE TABLE runtime_managed_history(
			suspension_id TEXT PRIMARY KEY, recovery_id TEXT, run_id TEXT, revision INTEGER, payload_json TEXT
		)`); err != nil {
			t.Fatal(err)
		}
		if _, err = raw.Exec("INSERT INTO runtime_managed_history(suspension_id,recovery_id,run_id,revision,payload_json) VALUES(?,?,?,?,?)", "old", "old-recovery", "old-run", 1, []byte(payload)); err != nil {
			t.Fatal(err)
		}
		if err = raw.Close(); err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		opened, err := OpenExisting(t.Context(), path)
		if !errors.Is(err, ErrUnsupportedSchema) {
			if opened != nil {
				_ = opened.Close()
			}
			t.Fatalf("retired terminal wire accepted: %v", err)
		}
		after, err := os.ReadFile(path)
		if err != nil || string(before) != string(after) {
			t.Fatalf("rejected profile changed: %v", err)
		}
	}
}
