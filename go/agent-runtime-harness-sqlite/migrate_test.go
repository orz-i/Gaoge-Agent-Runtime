package harnesssqlite_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	harnesssqlite "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness-sqlite"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite/profile"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite/profile/encrypted"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite/profile/testprofile"
)

func TestHarnessMigrateNoOpAndSchemaRejection(t *testing.T) {
	if harnesssqlite.SchemaVersion() != 5 {
		t.Fatalf("expected Harness SchemaVersion=5, got %d", harnesssqlite.SchemaVersion())
	}

	path, host := newHost(t)
	if err := host.Close(); err != nil {
		t.Fatal(err)
	}

	res, err := harnesssqlite.Migrate(t.Context(), path)
	if err != nil {
		t.Fatalf("current-version Migrate failed: %v", err)
	}
	if res.FromVersion != 5 || res.ToVersion != 5 || res.Migrated || res.BackupPath != "" {
		t.Fatalf("unexpected current-version Migrate result: %+v", res)
	}

	// Future version fails closed without creating a backup.
	execHarnessPragma(t, nil, path, "PRAGMA user_version = 6")
	futureRes, err := harnesssqlite.Migrate(t.Context(), path)
	if !errors.Is(err, profile.ErrUnsupportedSchema) {
		t.Fatalf("expected ErrUnsupportedSchema for v6, got %v", err)
	}
	if futureRes.Migrated || futureRes.BackupPath != "" {
		t.Fatalf("unexpected future Migrate result: %+v", futureRes)
	}

	// Wrong application_id on an older version fails with ErrUnsupportedSchema and restores cleanly.
	execHarnessPragma(t, nil, path, "PRAGMA application_id = 123; PRAGMA user_version = 4")
	beforeWrongID, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	wrongIDRes, err := harnesssqlite.Migrate(t.Context(), path)
	if !errors.Is(err, profile.ErrUnsupportedSchema) {
		t.Fatalf("expected ErrUnsupportedSchema for wrong application_id, got %v", err)
	}
	if wrongIDRes.Migrated || wrongIDRes.BackupPath == "" {
		t.Fatalf("expected backup path preserved on failed wrong-id migration: %+v", wrongIDRes)
	}
	afterWrongID, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(afterWrongID, beforeWrongID) {
		t.Fatalf("failed migration did not restore original Harness DB bytes: err=%v", err)
	}

	// Valid application_id on unregistered older version fails with ErrUnsupportedSchema and restores cleanly.
	execHarnessPragma(t, nil, path, fmt.Sprintf("PRAGMA application_id = %d; PRAGMA user_version = 4", 0x47414853))
	beforeV4, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	v4Res, err := harnesssqlite.Migrate(t.Context(), path)
	if !errors.Is(err, profile.ErrUnsupportedSchema) {
		t.Fatalf("expected ErrUnsupportedSchema for v4, got %v", err)
	}
	if v4Res.Migrated || v4Res.BackupPath == "" {
		t.Fatalf("expected backup path preserved on failed v4 migration: %+v", v4Res)
	}
	afterV4, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(afterV4, beforeV4) {
		t.Fatalf("failed v4 migration did not restore original Harness DB bytes: err=%v", err)
	}
}

func TestHarnessMigrateWithEncryptedProfile(t *testing.T) {
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		t.Fatal(err)
	}
	defer clear(key[:])
	open := encrypted.WithKey(&key)

	path := filepath.Join(testprofile.Dir(t), "harness-enc.sqlite")
	store, err := harnesssqlite.CreateNewWith(t.Context(), path, open)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	res, err := harnesssqlite.MigrateWith(t.Context(), path, open)
	if err != nil {
		t.Fatalf("encrypted MigrateWith failed: %v", err)
	}
	if res.FromVersion != harnesssqlite.SchemaVersion() || res.ToVersion != harnesssqlite.SchemaVersion() || res.Migrated || res.BackupPath != "" {
		t.Fatalf("unexpected encrypted MigrateWith result: %+v", res)
	}

	reopened, err := harnesssqlite.OpenExistingWith(t.Context(), path, open)
	if err != nil {
		t.Fatalf("reopen encrypted Harness DB: %v", err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
}

func execHarnessPragma(t *testing.T, open profile.OpenConnection, path string, stmt string) {
	t.Helper()
	db, err := open.OpenExisting(t.Context(), path, func(ctx context.Context, db *sql.DB) error {
		_, err := db.ExecContext(ctx, stmt)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}
