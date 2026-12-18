package profile

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

// MigrationResult reports the outcome of a pre-backup in-place schema migration.
type MigrationResult struct {
	FromVersion int
	ToVersion   int
	Migrated    bool
	BackupPath  string
}

// MigrateFunc upgrades an open SQLite database from currentVersion to the target schema version.
type MigrateFunc func(ctx context.Context, db *sql.DB, currentVersion int) (targetVersion int, err error)

// Migrate upgrades an existing private SQLite database in place after creating a sibling backup.
func Migrate(ctx context.Context, path string, targetVersion int, migrate MigrateFunc, validate Setup) (MigrationResult, error) {
	return OpenConnection(nil).Migrate(ctx, path, targetVersion, migrate, validate)
}

// Migrate upgrades an existing private SQLite database in place through the chosen connection.
func (open OpenConnection) Migrate(ctx context.Context, path string, targetVersion int, migrate MigrateFunc, validate Setup) (MigrationResult, error) {
	if migrate == nil || validate == nil || ctx == nil || targetVersion <= 0 || strings.TrimSpace(path) == "" || path == ":memory:" {
		return MigrationResult{}, kernel.ErrInvalidInput
	}
	if err := ctx.Err(); err != nil {
		return MigrationResult{}, err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return MigrationResult{}, err
	}

	var currentVersion int
	probeDB, err := open.OpenExisting(ctx, abs, func(ctx context.Context, db *sql.DB) error {
		if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&currentVersion); err != nil {
			return err
		}
		if currentVersion == targetVersion {
			return validate(ctx, db)
		}
		if currentVersion <= 0 || currentVersion > targetVersion {
			return fmt.Errorf("%w: existing database has version %d (target %d)", ErrUnsupportedSchema, currentVersion, targetVersion)
		}
		return checkpointWAL(ctx, db)
	})
	if err != nil {
		return MigrationResult{}, err
	}
	if err := probeDB.Close(); err != nil {
		return MigrationResult{}, err
	}
	if currentVersion == targetVersion {
		return MigrationResult{
			FromVersion: currentVersion,
			ToVersion:   targetVersion,
			Migrated:    false,
		}, nil
	}

	if err := ensureNoSidecars(abs); err != nil {
		return MigrationResult{}, err
	}

	backupPath, err := createMigrationBackup(abs, currentVersion)
	if err != nil {
		return MigrationResult{}, err
	}

	migrationErr := open.runMigrationPass(ctx, abs, currentVersion, targetVersion, migrate, validate)
	if migrationErr != nil {
		restoreErr := restoreFromBackup(abs, backupPath)
		result := MigrationResult{
			FromVersion: currentVersion,
			ToVersion:   currentVersion,
			Migrated:    false,
			BackupPath:  backupPath,
		}
		if restoreErr != nil {
			return result, fmt.Errorf("SQLite migration failed and restore from backup %s also failed: %w", backupPath, errors.Join(migrationErr, restoreErr))
		}
		return result, fmt.Errorf("SQLite migration failed (original database restored from backup %s): %w", backupPath, migrationErr)
	}

	return MigrationResult{
		FromVersion: currentVersion,
		ToVersion:   targetVersion,
		Migrated:    true,
		BackupPath:  backupPath,
	}, nil
}

func (open OpenConnection) runMigrationPass(ctx context.Context, abs string, currentVersion int, targetVersion int, migrate MigrateFunc, validate Setup) error {
	db, err := open.OpenExisting(ctx, abs, func(ctx context.Context, db *sql.DB) error {
		newVersion, err := migrate(ctx, db, currentVersion)
		if err != nil {
			return err
		}
		if newVersion != targetVersion {
			return fmt.Errorf("%w: migration returned version %d, expected %d", ErrUnsupportedSchema, newVersion, targetVersion)
		}
		var actualVersion int
		if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&actualVersion); err != nil {
			return err
		}
		if actualVersion != targetVersion {
			return fmt.Errorf("%w: database user_version is %d after migration, expected %d", ErrUnsupportedSchema, actualVersion, targetVersion)
		}
		if err := validate(ctx, db); err != nil {
			return err
		}
		return checkpointWAL(ctx, db)
	})
	if err != nil {
		return err
	}
	if err := db.Close(); err != nil {
		return err
	}
	return ensureNoSidecars(abs)
}

func checkpointWAL(ctx context.Context, db *sql.DB) error {
	var busy, logFrames, checkpointed int
	if err := db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &checkpointed); err != nil {
		return err
	}
	if busy != 0 || (logFrames >= 0 && checkpointed != logFrames) {
		return fmt.Errorf("%w: SQLite WAL checkpoint incomplete (busy=%d log=%d checkpointed=%d)", ErrUnsupportedSchema, busy, logFrames, checkpointed)
	}
	return nil
}

func ensureNoSidecars(abs string) error {
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, statErr := os.Lstat(abs + suffix); statErr == nil {
			return fmt.Errorf("%w: SQLite sidecar remains: %s", ErrUnsupportedSchema, abs+suffix)
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return statErr
		}
	}
	return nil
}

func createMigrationBackup(abs string, currentVersion int) (string, error) {
	base := fmt.Sprintf("%s.bak-%s-v%d", abs, time.Now().UTC().Format("20060102T150405Z"), currentVersion)
	dst, backupPath, err := createExclusiveBackupFile(base)
	if err != nil {
		return "", err
	}
	completed := false
	defer func() {
		if !completed {
			_ = dst.Close()
			_ = os.Remove(backupPath)
		}
	}()

	src, err := os.Open(abs)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = src.Close()
		return "", err
	}
	if err := src.Close(); err != nil {
		return "", err
	}
	if err := dst.Sync(); err != nil {
		return "", err
	}
	if err := dst.Close(); err != nil {
		return "", err
	}
	if err := syncProfileDirectory(filepath.Dir(abs)); err != nil {
		return "", err
	}
	completed = true
	return backupPath, nil
}

func createExclusiveBackupFile(base string) (*os.File, string, error) {
	for attempt := 0; attempt < 100; attempt++ {
		candidate := base
		if attempt > 0 {
			candidate = fmt.Sprintf("%s-%d", base, attempt)
		}
		file, err := os.OpenFile(candidate, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err == nil {
			return file, candidate, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, "", err
		}
	}
	return nil, "", fmt.Errorf("create SQLite migration backup %s: %w", base, os.ErrExist)
}

func restoreFromBackup(abs string, backupPath string) error {
	dir := filepath.Dir(abs)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(abs)+".restore-*")
	if err != nil {
		return err
	}
	staged := tmp.Name()
	renamed := false
	defer func() {
		if !renamed {
			_ = tmp.Close()
			_ = os.Remove(staged)
		}
	}()

	src, err := os.Open(backupPath)
	if err != nil {
		return err
	}
	if _, err := io.Copy(tmp, src); err != nil {
		_ = src.Close()
		return err
	}
	if err := src.Close(); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Remove(abs + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := os.Rename(staged, abs); err != nil {
		return err
	}
	renamed = true
	return syncProfileDirectory(dir)
}

func syncProfileDirectory(dirPath string) error {
	dir, err := openProfileDirectoryForSync(dirPath)
	if err != nil {
		return fmt.Errorf("SQLite profile directory cannot be synced: %w", err)
	}
	syncErr := dir.Sync()
	closeErr := dir.Close()
	if syncErr != nil {
		return fmt.Errorf("SQLite profile directory sync failed: %w", syncErr)
	}
	if closeErr != nil {
		return fmt.Errorf("SQLite profile directory close failed: %w", closeErr)
	}
	return nil
}
