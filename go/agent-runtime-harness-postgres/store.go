// Package harnesspostgres binds Harness persistence to a PostgreSQL connection.
package harnesspostgres

import (
	"errors"
	"fmt"
	"strings"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/internal/harnessstore"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/internal/pgschema"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrNilDatabase       = errors.New("harness postgres database is nil")
	ErrUnsupportedSchema = errors.New("unsupported PostgreSQL Harness schema")
)

// Store takes row locks inside the caller's PostgreSQL transaction.
type Store struct{ *harnessstore.Relational }

var _ harness.Store = (*Store)(nil)

// New attaches to a profile initialized and verified at startup.
func New(db *gorm.DB) (*Store, error) {
	if err := checkProfile(db); err != nil {
		return nil, err
	}
	if err := harnessstore.RejectRetiredFacts(db); err != nil {
		return nil, err
	}
	return &Store{Relational: harnessstore.New(db, clause.Locking{Strength: clause.LockingStrengthUpdate})}, nil
}

// VerifyNativeSchema reads the current schema only. No DDL or row mutations.
func VerifyNativeSchema(db *gorm.DB) error {
	if err := checkProfile(db); err != nil {
		return err
	}
	return verifyModels(db, harnessstore.Models())
}

func verifyModels(db *gorm.DB, models []any) error {
	if err := pgschema.Verify(db, models); err != nil {
		return fmt.Errorf("%w: %w", ErrUnsupportedSchema, err)
	}
	return nil
}

// Migrate creates a complete fresh profile. Existing profiles must already
// match the model contract, including the predicates on partial unique indexes.
func Migrate(db *gorm.DB) error {
	if db == nil {
		return ErrNilDatabase
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := checkProfile(tx); err != nil {
			return err
		}
		models := harnessstore.Models()
		present, err := pgschema.Present(tx, models)
		if err != nil {
			return err
		}
		if !present {
			if err := tx.Migrator().CreateTable(models...); err != nil {
				return err
			}
		}
		if err := verifyModels(tx, models); err != nil {
			return err
		}
		if err := checkInvocationRoots(tx); err != nil {
			return err
		}
		return harnessstore.RejectRetiredFacts(tx)
	})
}

func checkProfile(db *gorm.DB) error {
	if db == nil {
		return ErrNilDatabase
	}
	if db.Name() != "postgres" {
		return fmt.Errorf("%w: PostgreSQL required", ErrUnsupportedSchema)
	}
	retired, err := pgschema.AnyNamed(db, []string{
		"agent_harness_budgets", "agent_harness_managed_recovery", "agent_harness_managed_authority",
	})
	if err != nil {
		return err
	}
	if retired {
		return fmt.Errorf("%w: %w: obsolete Host authority tables", ErrUnsupportedSchema, harness.ErrConflict)
	}
	// Capability/Version columns cannot certify a first-party Agent.
	if err := db.Raw(`SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_attribute a
		JOIN pg_catalog.pg_class r ON r.oid=a.attrelid
		JOIN pg_catalog.pg_namespace n ON n.oid=r.relnamespace
		WHERE n.nspname=pg_catalog.current_schema() AND r.relname=?
		AND a.attnum>0 AND NOT a.attisdropped AND a.attname IN ('capability_key', 'definition_version'))`,
		harnessstore.InvocationRecord{}.TableName()).Row().Scan(&retired); err != nil {
		return err
	}
	if retired {
		return fmt.Errorf("%w: %w: obsolete invocation columns", ErrUnsupportedSchema, harness.ErrConflict)
	}
	return nil
}

func checkInvocationRoots(db *gorm.DB) error {
	// Older Stores could persist whitespace-only parents. Runtime treats them
	// as roots, but the root index covers only the canonical empty string.
	// Use Go's whitespace semantics and leave historical data for host review.
	rows, err := db.Model(&harnessstore.InvocationRecord{}).Select("parent_item_id").Where("parent_item_id <> ?", "").Rows()
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var parentItemID string
		if err = rows.Scan(&parentItemID); err != nil {
			return err
		}
		if strings.TrimSpace(parentItemID) == "" {
			return fmt.Errorf("%w: whitespace-only invocation parent_item_id requires host review", ErrUnsupportedSchema)
		}
	}
	return rows.Err()
}
