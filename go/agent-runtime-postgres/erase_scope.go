package postgres

import (
	"context"
	"strings"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-postgres/models"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget/sqlledger"
	"gorm.io/gorm"
)

// ScopeEraseRequest selects the complete, quiescent graph authorized by the caller.
// RunIDs must include the children whose incoming relations should be erased.
type ScopeEraseRequest struct {
	RunIDs         []string
	BudgetScopeIDs []string
}

// EraseTableSpec identifies an adapter-owned table and its scope key.
type EraseTableSpec struct {
	Table, Column string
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

const eraseBatchSize = 512 // below both SQLite and PostgreSQL bind parameter limits

// EraseScope deletes the selected rows within the caller's transaction.
// The caller owns commit and rollback. Empty ID lists select no rows.
func EraseScope(ctx context.Context, tx *gorm.DB, req ScopeEraseRequest) error {
	if tx == nil {
		return ErrNilDatabase
	}
	runs, budgets := normalizedEraseIDs(req.RunIDs), normalizedEraseIDs(req.BudgetScopeIDs)
	for _, spec := range EraseTables() {
		ids := runs
		if spec.Table == sqlledger.Table {
			ids = budgets
		}
		for len(ids) > 0 {
			n := min(len(ids), eraseBatchSize)
			if err := tx.WithContext(ctx).Exec("DELETE FROM "+spec.Table+" WHERE "+spec.Column+" IN ?", ids[:n]).Error; err != nil {
				return err
			}
			ids = ids[n:]
		}
	}
	return nil
}

func normalizedEraseIDs(ids []string) []string {
	seen := make(map[string]bool, len(ids))
	result := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			result = append(result, id)
		}
	}
	return result
}
