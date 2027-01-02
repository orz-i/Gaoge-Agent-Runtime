package postgres

import (
	"errors"
	"fmt"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-postgres/models"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget/sqlledger"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/internal/pgschema"
	"gorm.io/gorm"
)

var ErrNilDatabase = errors.New("postgres kernel store database is nil")
var ErrUnsupportedSchema = errors.New("unsupported PostgreSQL Kernel profile: stop the previous writer and initialize a fresh profile")

// Models returns the GORM schema models managed by this adapter.
// Hosts use Migrate(db) to initialize or verify the current profile.
func Models() []any {
	return []any{
		&models.KernelRunRecord{}, &models.KernelStateHistoryRecord{}, &models.KernelRunIdentityRecord{}, &models.KernelEventRecord{}, &models.KernelTransitionOutboxRecord{},
		&models.KernelEffectRecord{},
		&models.RunRelationRecord{}, &sqlledger.Record{},
	}
}

// SchemaVersion is the storage cohort encoded in the Effect phase CHECK.
func SchemaVersion() int { return 18 }

// Migrate initializes an absent kernel or verifies a complete kernel in
// place. It never repairs partial tables, indexes or incompatible records.
func Migrate(db *gorm.DB) error {
	if db == nil {
		return ErrNilDatabase
	}
	if db.Name() != "postgres" {
		return ErrUnsupportedSchema
	}
	return db.Transaction(func(tx *gorm.DB) error {
		models := Models()
		present, err := pgschema.Present(tx, models)
		if err != nil {
			return err
		}
		if !present {
			if err := rejectRetiredTables(tx); err != nil {
				return err
			}
			if err := tx.Migrator().CreateTable(models...); err != nil {
				return err
			}
		}
		if err := VerifyNativeSchema(tx); err != nil {
			return err
		}
		return validateNativeBudgetBindings(tx)
	})
}

func rejectRetiredTables(db *gorm.DB) error {
	retired := []string{"agent_harness_budgets", "agent_kernel_child_effect_grants", "agent_kernel_grant_identities", "agent_kernel_owned_retirements", "agent_kernel_managed_transfers", "agent_kernel_managed_authority", "agent_kernel_managed_history", "agent_kernel_effect_owners"}
	found, err := pgschema.AnyNamed(db, retired)
	if err != nil {
		return err
	}
	if found {
		return ErrUnsupportedSchema
	}
	return nil
}

// Validate matching native bindings on initialization and reinitialization.
func validateNativeBudgetBindings(db *gorm.DB) error {
	members := `SELECT b.id AS scope, x.key AS run_id, COALESCE(x.value->>'parentRunID','') AS parent
		FROM agent_runtime_budgets b CROSS JOIN LATERAL jsonb_each(COALESCE(NULLIF(b.payload_json::jsonb->'runs','null'::jsonb),'{}'::jsonb)) x`
	var invalid int64
	err := db.Raw(`WITH members AS (` + members + `)
		SELECT COUNT(*) FROM (
			SELECT r.run_id FROM agent_kernel_runs r JOIN members m ON m.run_id=r.run_id
			WHERE (r.budget_scope_id<>'' OR (r.kind='agent' AND r.status IN ('running','waiting_input','paused_budget','paused_user')))
			  AND (r.budget_scope_id<>m.scope OR r.logical_parent_run_id<>m.parent)
			UNION ALL
			SELECT r.run_id FROM agent_kernel_runs r WHERE r.budget_scope_id<>''
			 AND NOT EXISTS (SELECT 1 FROM members m WHERE m.run_id=r.run_id AND m.scope=r.budget_scope_id AND m.parent=r.logical_parent_run_id)
		) invalid`).Scan(&invalid).Error
	if err != nil {
		return err
	}
	if invalid != 0 {
		return fmt.Errorf("%w: inconsistent native budget bindings", ErrUnsupportedSchema)
	}
	return nil
}
