package harnesspostgres

import (
	"context"
	"encoding/json"
	"strings"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"gorm.io/gorm"
)

// The Host transaction verifies only its frozen budget selection. Native
// accounting is observed by the Runner and admitted by Kernel creation.
func retryBudgetRequiredTx(ctx context.Context, tx *gorm.DB, turnID string) (bool, error) {
	var turns []turnRecord
	if err := tx.WithContext(ctx).Where("id = ?", turnID).Limit(1).Find(&turns).Error; err != nil {
		return false, err
	}
	if len(turns) == 0 {
		return false, harness.ErrConflict
	}
	var configs []configRecord
	if err := tx.WithContext(ctx).Where("id = ?", turns[0].ConfigSnapshotID).
		Limit(1).Find(&configs).Error; err != nil {
		return false, err
	}
	// Standalone Store conformance may persist Turns with arbitrary Config
	// IDs. A real sealed Turn must still retain its original frozen selection.
	if len(configs) == 0 {
		if strings.HasPrefix(turns[0].ConfigSnapshotID, "hcfg_") {
			return false, harness.ErrConflict
		}
		return false, nil // explicit unsealed Store conformance
	}
	var config harness.ConfigSnapshot
	if err := json.Unmarshal([]byte(configs[0].PayloadJSON), &config); err != nil ||
		config.ContentHash != configs[0].ContentHash {
		return false, harness.ErrConflict
	}
	frozenRequired, verifyErr := harness.FrozenRetryBudgetRequirement(config, turnID, turns[0].ConfigSnapshotID)
	return frozenRequired, verifyErr
}
