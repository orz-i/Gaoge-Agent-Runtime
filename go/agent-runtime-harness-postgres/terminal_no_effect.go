package harnesspostgres

import (
	"context"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"gorm.io/gorm"
)

// A root retry may not inherit any retired Host execution claim. Its
// original terminal observation is the same native projection witness.
func originalRetryEffectTx(ctx context.Context, tx *gorm.DB, owner harness.Invocation) error {
	var count int64
	if err := tx.Model(&itemRecord{}).Where("turn_id = ? AND invocation_id = ? AND parent_item_id = ?",
		owner.TurnID, owner.ID, harness.ExecutionDispatchParentItemID).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 || !harness.RetryOriginalOperationEvidenceValid(ctx, nil, owner) {
		return harness.ErrConflict
	}
	return nil
}
