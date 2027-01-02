package postgres

import (
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func openIsolatedRealPostgres(tb testing.TB, dsn string) (*gorm.DB, string) {
	tb.Helper()
	parsed, err := url.Parse(dsn)
	if err != nil || parsed.Scheme == "" {
		tb.Fatalf("TEST_POSTGRES_DSN must be a PostgreSQL URL: %v", err)
	}
	admin, err := gorm.Open(postgres.Open(dsn), realPostgresTestConfig())
	if err != nil {
		tb.Fatalf("open real PostgreSQL admin connection: %v", err)
	}
	schema := "agent_runtime_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if err = admin.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
		tb.Fatalf("create isolated PostgreSQL schema: %v", err)
	}
	query := parsed.Query()
	query.Set("search_path", schema)
	parsed.RawQuery = query.Encode()
	isolatedDSN := parsed.String()
	db, err := gorm.Open(postgres.Open(isolatedDSN), realPostgresTestConfig())
	if err != nil {
		tb.Fatalf("open isolated PostgreSQL schema: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		tb.Fatal(err)
	}
	adminSQLDB, err := admin.DB()
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		_ = sqlDB.Close()
		_ = admin.Exec(`DROP SCHEMA IF EXISTS "` + schema + `" CASCADE`).Error
		_ = adminSQLDB.Close()
	})
	return db, isolatedDSN
}

func realPostgresTestConfig() *gorm.Config {
	return &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)}
}

func openKernelStoreTestDB(tb testing.TB) *gorm.DB {
	tb.Helper()
	dsn := "file:" + filepath.ToSlash(filepath.Join(tb.TempDir(), "kernel.db")) + "?_busy_timeout=5000&_journal_mode=WAL"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		tb.Fatalf("open kernel store test db: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		tb.Fatalf("resolve kernel store sql db: %v", err)
	}
	tb.Cleanup(func() {
		_ = sqlDB.Close()
	})
	// Exercise GORM store semantics on SQLite, without invoking PostgreSQL DDL.
	if err = db.Migrator().CreateTable(Models()...); err != nil {
		tb.Fatalf("migrate kernel store test db: %v", err)
	}
	return db
}
