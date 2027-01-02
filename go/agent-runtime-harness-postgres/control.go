package harnesspostgres

import (
	"context"
	"errors"
	"strings"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/internal/harnessstore"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/internal/transaction"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// HasTurns checks whether a database-wide authority can be initialized.
func HasTurns(ctx context.Context, tx *gorm.DB) (bool, error) {
	if err := transaction.Require(ctx, tx); err != nil {
		return false, err
	}
	var used bool
	err := tx.WithContext(ctx).Raw("SELECT EXISTS (SELECT 1 FROM " + harnessstore.TurnRecord{}.TableName() + ")").Scan(&used).Error
	return used, err
}

// LockControlTurn checks the original host identity and session owner before
// locking only the turn. The caller must hold this lock before locking runs.
func LockControlTurn(ctx context.Context, tx *gorm.DB, actor kernel.ActorRef, id string, host harness.HostRef) (uint64, error) {
	if err := transaction.Require(ctx, tx); err != nil {
		return 0, err
	}
	for _, key := range []string{actor.TenantID, actor.ActorID, id, host.Kind, host.ID} {
		if key == "" || key != strings.TrimSpace(key) {
			return 0, harness.ErrInvalidRequest
		}
	}
	var turn harnessstore.TurnRecord
	err := tx.WithContext(ctx).Table(harnessstore.TurnRecord{}.TableName()+" AS turns").
		Joins("JOIN "+harnessstore.SessionRecord{}.TableName()+" AS sessions ON sessions.id = turns.session_id").
		Where("turns.id = ? AND turns.host_turn_kind = ? AND turns.host_turn_id = ?", id, host.Kind, host.ID).
		Where("sessions.tenant_id = ? AND sessions.actor_id = ?", actor.TenantID, actor.ActorID).
		Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate, Table: clause.Table{Name: "turns"}}).
		Select("turns.revision").Take(&turn).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, harness.ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	if turn.Revision == 0 {
		return 0, harness.ErrConflict
	}
	return turn.Revision, nil
}
