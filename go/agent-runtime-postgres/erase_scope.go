package postgres

import (
	"context"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-postgres/models"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget/sqlledger"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/internal/transaction"
	"gorm.io/gorm"
)

// EraseTableSpec identifies an adapter-owned table and its scope key.
type EraseTableSpec struct {
	Table, Column string
}

// RetainedTables names the permanent ID reservations that outlive deletion.
func RetainedTables() []string {
	return []string{models.KernelRunIdentityRecord{}.TableName()}
}

// EraseTables returns a fresh list in deletion order. Permanent Run identities
// survive erasure so a previously admitted Run ID cannot be reused.
func EraseTables() []EraseTableSpec {
	return []EraseTableSpec{
		{models.KernelEventRecord{}.TableName(), "run_id"},
		{models.KernelTransitionOutboxRecord{}.TableName(), "run_id"},
		{models.KernelEffectRecord{}.TableName(), "run_id"},
		{models.KernelStateHistoryRecord{}.TableName(), "run_id"},
		{models.RunRelationRecord{}.TableName(), "child_run_id"},
		{sqlledger.Table, "id"},
		{models.KernelRunRecord{}.TableName(), "run_id"},
	}
}

// Erase deletes only the locked graph, on the original caller-owned
// transaction. A zero scope or a different transaction cannot erase by ID.
func (s *ActorScope) Erase(ctx context.Context, tx *gorm.DB) error {
	if s == nil || tx == nil || s.tx != tx {
		return gorm.ErrInvalidTransaction
	}
	return eraseRows(ctx, tx, s.runIDs, s.budgetIDs)
}

func eraseRows(ctx context.Context, tx *gorm.DB, runs, budgets []string) error {
	for _, spec := range EraseTables() {
		ids := runs
		if spec.Table == sqlledger.Table {
			ids = budgets
		}
		if err := transaction.DeleteIDs(ctx, tx, spec.Table, spec.Column, ids); err != nil {
			return err
		}
	}
	return nil
}
