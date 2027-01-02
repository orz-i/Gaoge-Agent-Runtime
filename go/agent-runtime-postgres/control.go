package postgres

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-postgres/models"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/internal/transaction"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// HasRunIdentities is a global initialization guard. A permanent reservation
// still belongs to the original authority even after the run was erased.
func HasRunIdentities(ctx context.Context, tx *gorm.DB) (bool, error) {
	if err := transaction.Require(ctx, tx); err != nil {
		return false, err
	}
	var used bool
	err := tx.WithContext(ctx).Raw("SELECT EXISTS (SELECT 1 FROM " + models.KernelRunRecord{}.TableName() + ") OR EXISTS (SELECT 1 FROM " + models.KernelRunIdentityRecord{}.TableName() + ")").Scan(&used).Error
	return used, err
}

// Controls and erasure both lock ancestors before descendants, breaking ties
// by ID. An absent parent is outside this lock set. Reject cycles before the
// first lock rather than giving different callers different orders.
func orderedRunIDs(parents map[string]string) ([]string, error) {
	ids := make([]string, 0, len(parents))
	depths := make(map[string]int, len(parents))
	for id := range parents {
		chain := []string{}
		current := id
		for {
			parent, found := parents[current]
			if !found {
				break
			}
			if depth, seen := depths[current]; seen {
				if depth < 0 {
					return nil, kernel.ErrConflict
				}
				break
			}
			depths[current] = -1
			chain = append(chain, current)
			current = parent
		}
		depth := depths[current]
		for i := len(chain) - 1; i >= 0; i-- {
			depth++
			depths[chain[i]] = depth
		}
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b string) int {
		if d := depths[a] - depths[b]; d != 0 {
			return d
		}
		return strings.Compare(a, b)
	})
	return ids, nil
}

func lockActorRun(ctx context.Context, tx *gorm.DB, actor kernel.ActorRef, id string) (models.KernelRunRecord, error) {
	if err := transaction.Require(ctx, tx); err != nil {
		return models.KernelRunRecord{}, err
	}
	if !validScope(actor.TenantID) || !validScope(actor.ActorID) || !validScope(id) {
		return models.KernelRunRecord{}, kernel.ErrInvalidInput
	}
	return lockKernelRun(tx.WithContext(ctx).Where("tenant_id = ? AND actor_id = ?", actor.TenantID, actor.ActorID), id)
}

// LockControlRuns compares the original observations while holding row locks
// until the caller commits or rolls back. The caller locks the owning turn first.
// Revision zero denotes a selected child whose run must not exist yet.
func LockControlRuns(ctx context.Context, tx *gorm.DB, actor kernel.ActorRef, runs map[string]kernel.Run) error {
	if err := transaction.Require(ctx, tx); err != nil {
		return err
	}
	if !validScope(actor.TenantID) || !validScope(actor.ActorID) || len(runs) == 0 {
		return kernel.ErrInvalidInput
	}
	parents := make(map[string]string, len(runs))
	for id, want := range runs {
		if !validScope(id) || want.ID != id || want.Actor != actor {
			return kernel.ErrConflict
		}
		parents[id] = kernel.RunParentID(want)
	}
	ids, err := orderedRunIDs(parents)
	if err != nil {
		return err
	}
	for _, id := range ids {
		want := runs[id]
		if want.Revision == 0 {
			// IDs are global. A foreign collision is not an absent child. Never
			// read its state or take a lock outside this actor's scope.
			var exists bool
			if err := tx.WithContext(ctx).Raw("SELECT EXISTS (SELECT 1 FROM "+models.KernelRunRecord{}.TableName()+" WHERE run_id = ?)", id).Scan(&exists).Error; err != nil {
				return err
			}
			if exists {
				return kernel.ErrConflict
			}
			continue
		}
		row, err := lockActorRun(ctx, tx, actor, id)
		if errors.Is(err, kernel.ErrNotFound) {
			return kernel.ErrConflict
		}
		if err != nil {
			return err
		}
		if row.Revision != want.Revision || row.Frontier != want.Frontier ||
			row.ParentRunID != want.ParentRunID || row.LogicalParentRunID != want.LogicalParentRunID ||
			row.ThreadID != want.Thread.ID || row.ThreadKind != want.Thread.Kind || row.Kind != string(want.Kind) {
			return kernel.ErrConflict
		}
		// A matching revision does not excuse a corrupt checkpoint or history.
		if _, err := kernelSnapshotFrom(tx.WithContext(ctx), row); err != nil {
			return err
		}
	}
	return nil
}

// LockControlFrontier reads the current run and its own original effect under
// the same lock order as Commit. No unrelated effect can be locked by ID.
func LockControlFrontier(ctx context.Context, tx *gorm.DB, actor kernel.ActorRef, id string, revision uint64) (kernel.Snapshot, kernel.Effect, error) {
	row, err := lockActorRun(ctx, tx, actor, id)
	if err != nil {
		return kernel.Snapshot{}, kernel.Effect{}, err
	}
	if revision == 0 || row.Revision != revision {
		return kernel.Snapshot{}, kernel.Effect{}, kernel.ErrConflict
	}
	db := tx.WithContext(ctx)
	snapshot, err := kernelSnapshotFrom(db, row)
	if err != nil || row.Frontier == "" {
		return snapshot, kernel.Effect{}, err
	}
	var effect models.KernelEffectRecord
	err = db.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).Where("run_id = ? AND id = ?", id, row.Frontier).Take(&effect).Error
	return snapshot, pgEffect(effect), translateKernelError(err)
}
