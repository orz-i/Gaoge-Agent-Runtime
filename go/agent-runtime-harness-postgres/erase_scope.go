package harnesspostgres

import (
	"context"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/internal/harnessstore"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/internal/transaction"
	"gorm.io/gorm"
)

// EraseTableSpec identifies an adapter-owned table and its scope key.
type EraseTableSpec struct {
	Table, Column string
}

// EraseTables returns a fresh list in dependency-safe deletion order.
func EraseTables() []EraseTableSpec {
	return []EraseTableSpec{
		{harnessstore.ItemRecord{}.TableName(), "turn_id"},
		{harnessstore.InteractionRecord{}.TableName(), "turn_id"},
		{harnessstore.InvocationRecord{}.TableName(), "turn_id"},
		{harnessstore.ConfigRecord{}.TableName(), "turn_id"},
		{harnessstore.TurnRecord{}.TableName(), "id"},
		{harnessstore.ContextArtifactRecord{}.TableName(), "scope_id"},
		{harnessstore.ContextHeadRecord{}.TableName(), "scope_id"},
		{harnessstore.ContextCheckpointRecord{}.TableName(), "scope_id"},
		{harnessstore.SessionRecord{}.TableName(), "id"},
	}
}

// Erase deletes only the locked graph, on the original caller-owned
// transaction. A zero scope or a different transaction cannot erase by ID.
func (s *ActorScope) Erase(ctx context.Context, tx *gorm.DB) error {
	if s == nil || tx == nil || s.tx != tx || !s.verified {
		return gorm.ErrInvalidTransaction
	}
	return eraseRows(ctx, tx, s.turnIDs, s.sessionIDs)
}

func eraseRows(ctx context.Context, tx *gorm.DB, turns, sessions []string) error {
	for _, spec := range EraseTables() {
		ids := turns
		if spec.Column == "scope_id" || spec.Table == (harnessstore.SessionRecord{}).TableName() {
			ids = sessions
		}
		if err := transaction.DeleteIDs(ctx, tx, spec.Table, spec.Column, ids); err != nil {
			return err
		}
	}
	return nil
}
