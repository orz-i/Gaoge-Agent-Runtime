package sqlite_test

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

	kernelsqlite "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite/profile"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite/profile/encrypted"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite/profile/testprofile"
)

func TestKernelMigrateNoOpAndSchemaRejection(t *testing.T) {
	if kernelsqlite.SchemaVersion() != expectedKernelSchemaVersion {
		t.Fatalf("expected Kernel SchemaVersion=%d, got %d", expectedKernelSchemaVersion, kernelsqlite.SchemaVersion())
	}

	dir := testprofile.Dir(t)
	path := filepath.Join(dir, "kernel.sqlite")
	store, err := kernelsqlite.CreateNew(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	res, err := kernelsqlite.Migrate(t.Context(), path)
	if err != nil {
		t.Fatalf("current-version Migrate failed: %v", err)
	}
	if res.FromVersion != expectedKernelSchemaVersion || res.ToVersion != expectedKernelSchemaVersion || res.Migrated || res.BackupPath != "" {
		t.Fatalf("unexpected current-version Migrate result: %+v", res)
	}

	// Future version fails closed without creating a backup.
	setKernelUserVersion(t, nil, path, expectedKernelSchemaVersion+1)
	futureRes, err := kernelsqlite.Migrate(t.Context(), path)
	if !errors.Is(err, kernelsqlite.ErrUnsupportedSchema) {
		t.Fatalf("expected ErrUnsupportedSchema for future version, got %v", err)
	}
	if futureRes.Migrated || futureRes.BackupPath != "" {
		t.Fatalf("unexpected future Migrate result: %+v", futureRes)
	}

	// Older unregistered version creates backup, fails with ErrUnsupportedSchema, and restores cleanly.
	setKernelUserVersion(t, nil, path, 18)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	olderRes, err := kernelsqlite.Migrate(t.Context(), path)
	if !errors.Is(err, kernelsqlite.ErrUnsupportedSchema) {
		t.Fatalf("expected ErrUnsupportedSchema for v18, got %v", err)
	}
	if olderRes.Migrated || olderRes.BackupPath == "" {
		t.Fatalf("expected backup path preserved on failed older migration: %+v", olderRes)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, before) {
		t.Fatalf("failed migration did not restore original Kernel DB bytes: err=%v", err)
	}
	backup, err := os.ReadFile(olderRes.BackupPath)
	if err != nil || !bytes.Equal(backup, before) {
		t.Fatalf("Kernel backup bytes mismatch: err=%v", err)
	}
}

func TestKernelMigrateWithEncryptedProfile(t *testing.T) {
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		t.Fatal(err)
	}
	defer clear(key[:])
	open := encrypted.WithKey(&key)

	path := filepath.Join(testprofile.Dir(t), "kernel-enc.sqlite")
	store, err := kernelsqlite.CreateNewWith(t.Context(), path, open)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	res, err := kernelsqlite.MigrateWith(t.Context(), path, open)
	if err != nil {
		t.Fatalf("encrypted MigrateWith failed: %v", err)
	}
	if res.FromVersion != kernelsqlite.SchemaVersion() || res.ToVersion != kernelsqlite.SchemaVersion() || res.Migrated || res.BackupPath != "" {
		t.Fatalf("unexpected encrypted MigrateWith result: %+v", res)
	}

	reopened, err := kernelsqlite.OpenExistingWith(t.Context(), path, open)
	if err != nil {
		t.Fatalf("reopen encrypted Kernel DB: %v", err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
}

func setKernelUserVersion(t *testing.T, open profile.OpenConnection, path string, version int) {
	t.Helper()
	db, err := open.OpenExisting(t.Context(), path, func(ctx context.Context, db *sql.DB) error {
		_, err := db.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", version))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}
