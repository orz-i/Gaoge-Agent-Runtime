package harnesspostgres

import (
	"context"
	"strings"

	"gorm.io/gorm"
)

// ScopeEraseRequest selects the complete, quiescent graph authorized by the caller.
// SessionIDs also select Context scopes. Supply TurnIDs explicitly for Turn data.
type ScopeEraseRequest struct {
	SessionIDs []string
	TurnIDs    []string
}

// EraseTableSpec identifies an adapter-owned table and its scope key.
type EraseTableSpec struct {
	Table, Column string
}

// EraseTables returns a fresh list in dependency-safe deletion order.
func EraseTables() []EraseTableSpec {
	return []EraseTableSpec{
		{itemRecord{}.TableName(), "turn_id"},
		{interactionRecord{}.TableName(), "turn_id"},
		{invocationRecord{}.TableName(), "turn_id"},
		{configRecord{}.TableName(), "turn_id"},
		{turnRecord{}.TableName(), "id"},
		{contextArtifactRecord{}.TableName(), "scope_id"},
		{contextHeadRecord{}.TableName(), "scope_id"},
		{contextCheckpointRecord{}.TableName(), "scope_id"},
		{sessionRecord{}.TableName(), "id"},
	}
}

// EraseScope deletes the selected rows within the caller's transaction.
// The caller owns commit and rollback. Empty ID lists select no rows.
func EraseScope(ctx context.Context, tx *gorm.DB, req ScopeEraseRequest) error {
	if tx == nil {
		return ErrNilDatabase
	}
	turns, sessions := normalizedEraseIDs(req.TurnIDs), normalizedEraseIDs(req.SessionIDs)
	for _, spec := range EraseTables() {
		ids := turns
		if spec.Column == "scope_id" || spec.Table == (sessionRecord{}).TableName() {
			ids = sessions
		}
		if len(ids) == 0 {
			continue
		}
		if err := tx.WithContext(ctx).Exec("DELETE FROM "+spec.Table+" WHERE "+spec.Column+" IN ?", ids).Error; err != nil {
			return err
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
