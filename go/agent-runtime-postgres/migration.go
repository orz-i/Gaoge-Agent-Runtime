package postgres

import (
	"errors"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-postgres/models"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget/sqlledger"
	"gorm.io/gorm"
)

var ErrNilDatabase = errors.New("postgres kernel store database is nil")
var ErrUnsupportedSchema = errors.New("unsupported PostgreSQL Kernel profile: stop the previous writer and initialize a fresh profile")

// Models returns the GORM schema models managed by this adapter.
// Hosts use Migrate(db) to initialize or verify the current profile.
func Models() []interface{} {
	return []interface{}{
		&models.KernelRunRecord{}, &models.KernelStateHistoryRecord{}, &models.KernelRunIdentityRecord{}, &models.KernelEventRecord{}, &models.KernelTransitionOutboxRecord{},
		&models.KernelEffectRecord{},
		&models.RunRelationRecord{}, &sqlledger.Record{},
	}
}

func Migrate(db *gorm.DB) error {
	if db == nil {
		return ErrNilDatabase
	}
	return db.Transaction(func(tx *gorm.DB) error {
		// Reject retired layouts before AutoMigrate can change any objects.
		migrator := tx.Migrator()
		for _, old := range []string{"agent_harness_budgets", "agent_kernel_child_effect_grants", "agent_kernel_grant_identities", "agent_kernel_owned_retirements", "agent_kernel_managed_transfers", "agent_kernel_managed_authority", "agent_kernel_managed_history", "agent_kernel_effect_owners"} {
			if migrator.HasTable(old) {
				return ErrUnsupportedSchema
			}
		}
		runs := &models.KernelRunRecord{}
		effects := &models.KernelEffectRecord{}
		// The named constraint distinguishes this wire format even when an
		// earlier draft has the same columns and contains no outstanding Effects.
		if (migrator.HasTable(runs) || migrator.HasTable(effects)) &&
			(!migrator.HasConstraint(effects, "agent_kernel_effects_v18_phase") || !migrator.HasColumn(effects, "InputJSON") ||
				!migrator.HasColumn(runs, "Frontier") || !migrator.HasTable(&models.KernelStateHistoryRecord{})) {
			return ErrUnsupportedSchema
		}
		if err := tx.AutoMigrate(Models()...); err != nil {
			return err
		}
		if err := validateNativeBudgetBindings(tx); err != nil {
			return err
		}

		return nil
	})
}

// Validate matching native bindings on initialization and reinitialization.
func validateNativeBudgetBindings(db *gorm.DB) error {
	members := `SELECT b.id AS scope, x.key AS run_id, COALESCE(x.value->>'parentRunID','') AS parent
		FROM agent_runtime_budgets b CROSS JOIN LATERAL jsonb_each(COALESCE(NULLIF(b.payload_json::jsonb->'runs','null'::jsonb),'{}'::jsonb)) x`
	if db.Name() == "sqlite" {
		members = `SELECT b.id AS scope, x.key AS run_id, COALESCE(json_extract(x.value,'$.parentRunID'),'') AS parent
			FROM agent_runtime_budgets b, json_each(b.payload_json,'$.runs') x`
	}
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
		return errors.New("postgres kernel migration requires reconciling inconsistent native budget bindings with the previous writer")
	}
	return nil
}
