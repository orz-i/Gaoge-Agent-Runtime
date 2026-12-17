package profile_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite/profile"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite/profile/encrypted"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite/profile/testprofile"
)

func createVersionedProfileDB(t *testing.T, open profile.OpenConnection, path string, version int, value string) {
	t.Helper()
	initV := func(ctx context.Context, db *sql.DB) error {
		if _, err := db.ExecContext(ctx, "PRAGMA journal_mode=WAL; CREATE TABLE items(id INTEGER PRIMARY KEY, val TEXT NOT NULL)"); err != nil {
			return err
		}
		if _, err := db.ExecContext(ctx, "INSERT INTO items(id, val) VALUES (1, ?)", value); err != nil {
			return err
		}
		if _, err := db.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", version)); err != nil {
			return err
		}
		return nil
	}
	db, err := open.CreateNew(t.Context(), path, initV, func(context.Context, *sql.DB) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateNoOpAtTargetVersion(t *testing.T) {
	dir := testprofile.Dir(t)
	path := filepath.Join(dir, "current.sqlite")
	createVersionedProfileDB(t, nil, path, 2, "keep")

	validated := false
	migratedCalled := false
	result, err := profile.Migrate(t.Context(), path, 2,
		func(ctx context.Context, db *sql.DB, currentVersion int) (int, error) {
			migratedCalled = true
			return 2, nil
		},
		func(ctx context.Context, db *sql.DB) error {
			validated = true
			return nil
		},
	)
	if err != nil {
		t.Fatalf("Migrate failed: %v", err)
	}
	if migratedCalled || !validated {
		t.Fatalf("unexpected callbacks: migrated=%v validated=%v", migratedCalled, validated)
	}
	if result.FromVersion != 2 || result.ToVersion != 2 || result.Migrated || result.BackupPath != "" {
		t.Fatalf("unexpected no-op result: %+v", result)
	}
	matches, err := filepath.Glob(path + ".bak-*")
	if err != nil || len(matches) != 0 {
		t.Fatalf("expected no backup files, got %v (err=%v)", matches, err)
	}
}

func TestMigrateUpgradesWithPreBackup(t *testing.T) {
	dir := testprofile.Dir(t)
	path := filepath.Join(dir, "upgrade.sqlite")
	createVersionedProfileDB(t, nil, path, 1, "original")
	originalBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	migrateV1ToV2 := func(ctx context.Context, db *sql.DB, currentVersion int) (int, error) {
		if currentVersion != 1 {
			return 0, profile.ErrUnsupportedSchema
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return 0, err
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(ctx, "ALTER TABLE items ADD COLUMN note TEXT NOT NULL DEFAULT 'upgraded'"); err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version = 2"); err != nil {
			return 0, err
		}
		if err := tx.Commit(); err != nil {
			return 0, err
		}
		return 2, nil
	}
	validateV2 := func(ctx context.Context, db *sql.DB) error {
		var val, note string
		if err := db.QueryRowContext(ctx, "SELECT val, note FROM items WHERE id = 1").Scan(&val, &note); err != nil {
			return err
		}
		if val != "original" || note != "upgraded" {
			return errors.New("unexpected migrated row")
		}
		return nil
	}

	result, err := profile.Migrate(t.Context(), path, 2, migrateV1ToV2, validateV2)
	if err != nil {
		t.Fatalf("Migrate failed: %v", err)
	}
	if result.FromVersion != 1 || result.ToVersion != 2 || !result.Migrated {
		t.Fatalf("unexpected migration result: %+v", result)
	}
	if !strings.HasPrefix(result.BackupPath, path+".bak-") || !strings.HasSuffix(result.BackupPath, "-v1") {
		t.Fatalf("unexpected backup path format: %q", result.BackupPath)
	}
	info, err := os.Lstat(result.BackupPath)
	if err != nil {
		t.Fatalf("stat backup: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("expected 0600 backup permissions, got %o", info.Mode().Perm())
	}
	backupBytes, err := os.ReadFile(result.BackupPath)
	if err != nil || !bytes.Equal(backupBytes, originalBytes) {
		t.Fatalf("backup bytes mismatch: err=%v", err)
	}

	db, err := profile.OpenExisting(t.Context(), path, validateV2)
	if err != nil {
		t.Fatalf("reopen migrated DB: %v", err)
	}
	defer func() { _ = db.Close() }()
	var version int
	if err := db.QueryRowContext(t.Context(), "PRAGMA user_version").Scan(&version); err != nil || version != 2 {
		t.Fatalf("expected user_version=2, got %d (err=%v)", version, err)
	}
}

func TestMigrateFailureRestoresOriginalAndKeepsBackup(t *testing.T) {
	dir := testprofile.Dir(t)
	path := filepath.Join(dir, "rollback.sqlite")
	createVersionedProfileDB(t, nil, path, 1, "keep-me")
	originalBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	validationErr := errors.New("post-migration validation rejected")
	result, err := profile.Migrate(t.Context(), path, 2,
		func(ctx context.Context, db *sql.DB, currentVersion int) (int, error) {
			if _, err := db.ExecContext(ctx, "UPDATE items SET val = 'mutated'; PRAGMA user_version = 2"); err != nil {
				return 0, err
			}
			return 2, nil
		},
		func(ctx context.Context, db *sql.DB) error {
			return validationErr
		},
	)
	if !errors.Is(err, validationErr) {
		t.Fatalf("expected validation error, got %v", err)
	}
	if result.Migrated || result.FromVersion != 1 || result.ToVersion != 1 || result.BackupPath == "" {
		t.Fatalf("unexpected failed migration result: %+v", result)
	}
	if !strings.Contains(err.Error(), result.BackupPath) {
		t.Fatalf("expected backup path %q in error %q", result.BackupPath, err.Error())
	}

	restoredBytes, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(restoredBytes, originalBytes) {
		t.Fatalf("original DB bytes were not restored cleanly: err=%v", err)
	}
	backupBytes, err := os.ReadFile(result.BackupPath)
	if err != nil || !bytes.Equal(backupBytes, originalBytes) {
		t.Fatalf("backup file was not kept intact: err=%v", err)
	}
}

func TestMigrateRejectsFutureOrZeroSchemaVersion(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version int
	}{
		{name: "zero", version: 0},
		{name: "future", version: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(testprofile.Dir(t), tc.name+".sqlite")
			createVersionedProfileDB(t, nil, path, tc.version, "data")
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			result, err := profile.Migrate(t.Context(), path, 2,
				func(ctx context.Context, db *sql.DB, currentVersion int) (int, error) {
					t.Fatal("migrate should not run for unsupported version")
					return 0, nil
				},
				func(ctx context.Context, db *sql.DB) error {
					t.Fatal("validate should not run for unsupported version")
					return nil
				},
			)
			if !errors.Is(err, profile.ErrUnsupportedSchema) {
				t.Fatalf("expected ErrUnsupportedSchema, got %v", err)
			}
			if result.Migrated || result.BackupPath != "" {
				t.Fatalf("expected empty result without backup, got %+v", result)
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(after, before) {
				t.Fatalf("unsupported DB was modified: err=%v", err)
			}
		})
	}
}

func TestEncryptedMigrateUpgradesAndRestoresOnFailure(t *testing.T) {
	dir := testprofile.Dir(t)
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		t.Fatal(err)
	}
	defer clear(key[:])
	open := encrypted.WithKey(&key)

	path := filepath.Join(dir, "secret.sqlite")
	createVersionedProfileDB(t, open, path, 1, "top-secret-value")
	originalBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(originalBytes, []byte("top-secret-value")) || bytes.Contains(originalBytes, []byte("SQLite format 3")) {
		t.Fatal("expected encrypted database bytes")
	}

	failErr := errors.New("simulated encrypted migration failure")
	failedRes, err := open.Migrate(t.Context(), path, 2,
		func(ctx context.Context, db *sql.DB, currentVersion int) (int, error) {
			if _, err := db.ExecContext(ctx, "UPDATE items SET val = 'corrupted'"); err != nil {
				return 0, err
			}
			return 0, failErr
		},
		func(context.Context, *sql.DB) error { return nil },
	)
	if !errors.Is(err, failErr) || failedRes.Migrated || failedRes.BackupPath == "" {
		t.Fatalf("unexpected failed encrypted migration: res=%+v err=%v", failedRes, err)
	}
	restoredBytes, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(restoredBytes, originalBytes) {
		t.Fatalf("encrypted DB not restored cleanly: err=%v", err)
	}

	result, err := open.Migrate(t.Context(), path, 2,
		func(ctx context.Context, db *sql.DB, currentVersion int) (int, error) {
			if _, err := db.ExecContext(ctx, "ALTER TABLE items ADD COLUMN tag TEXT NOT NULL DEFAULT 'enc-v2'; PRAGMA user_version = 2"); err != nil {
				return 0, err
			}
			return 2, nil
		},
		func(ctx context.Context, db *sql.DB) error {
			var val, tag string
			if err := db.QueryRowContext(ctx, "SELECT val, tag FROM items WHERE id = 1").Scan(&val, &tag); err != nil {
				return err
			}
			if val != "top-secret-value" || tag != "enc-v2" {
				return errors.New("unexpected encrypted migrated data")
			}
			return nil
		},
	)
	if err != nil {
		t.Fatalf("encrypted Migrate failed: %v", err)
	}
	if !result.Migrated || result.FromVersion != 1 || result.ToVersion != 2 || result.BackupPath == "" {
		t.Fatalf("unexpected encrypted migration result: %+v", result)
	}
	backupBytes, err := os.ReadFile(result.BackupPath)
	if err != nil || bytes.Contains(backupBytes, []byte("top-secret-value")) || bytes.Contains(backupBytes, []byte("SQLite format 3")) {
		t.Fatalf("encrypted backup must remain ciphertext: err=%v", err)
	}
}
