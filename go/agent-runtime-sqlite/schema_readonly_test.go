package sqlite_test

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	sqlite "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite"
)

func TestVerifyNativeSchemaReadOnly(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(privateDir(t), "kernel.sqlite")
	s, err := sqlite.CreateNew(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	uri := "file:" + filepath.ToSlash(path) + "?_pragma=foreign_keys(ON)&mode="
	edit := func(statement string) {
		db, err := sql.Open("sqlite", uri+"rw")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		if _, err = db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	edit("PRAGMA journal_mode=DELETE")
	verify := func(valid bool) {
		t.Helper()
		db, err := sql.Open("sqlite", uri+"ro")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		for range 2 {
			err = sqlite.VerifyNativeSchema(ctx, db)
			if valid && err != nil || !valid && !errors.Is(err, sqlite.ErrUnsupportedSchema) {
				t.Fatalf("expected valid=%t, got %v", valid, err)
			}
		}
		var mode string
		if err = db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil || mode != "delete" {
			t.Fatalf("journal changed: %q %v", mode, err)
		}
		if _, err = os.Stat(path + "-wal"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected WAL file: %v", err)
		}
	}
	verify(true)
	edit("DROP INDEX runtime_ready_due")
	verify(false)
	if _, err = sqlite.OpenExisting(ctx, path); !errors.Is(err, sqlite.ErrUnsupportedSchema) {
		t.Fatalf("incomplete profile opened: %v", err)
	}
	verify(false)
}
