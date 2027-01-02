package postgres

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-postgres/models"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/internal/kernelstore"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/internal/transaction"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ActorScope contains the actor's verified Run graph. Only keys locked on
// the original transaction are available for erasure.
type ActorScope struct {
	Runs              map[string]kernel.Run
	tx                *gorm.DB
	runIDs, budgetIDs []string
}

// PendingRun is an original quarantined frontier. The host must prove the
// matching refusal without dispatching anything or changing the ledger.
type PendingRun struct {
	kernel.Snapshot
	Effect     kernel.Effect
	Quarantine kernel.ExecutionQuarantine
}

// LockActorScope requires an existing transaction and a host writer fence.
// Lock the Harness Turns first. Then lock Runs in control order, inspect
// frontiers and ledger holds, and keep every lock through the host commit.
func LockActorScope(ctx context.Context, tx *gorm.DB, actor kernel.ActorRef, owners map[string]kernel.CreationOwner, whole bool, verify func(PendingRun) (budget.Reservation, error)) (*ActorScope, error) {
	if err := transaction.Require(ctx, tx); err != nil {
		return nil, err
	}
	if !validScope(actor.TenantID) || !validScope(actor.ActorID) {
		return nil, kernel.ErrInvalidInput
	}
	db := tx.WithContext(ctx)
	if err := checkScopeOrphans(db); err != nil {
		return nil, err
	}
	parents, err := scopeParents(db, actor, owners, whole)
	if err != nil {
		return nil, err
	}
	ids, err := orderedRunIDs(parents)
	if err != nil {
		return nil, err
	}
	scope := &ActorScope{tx: tx, runIDs: ids, budgetIDs: slices.Sorted(maps.Keys(owners)), Runs: make(map[string]kernel.Run, len(ids))}
	pending, err := scope.lockRuns(ctx, actor, parents, owners)
	if err != nil {
		return nil, err
	}
	if err := verifyPositiveRunIdentities(ctx, tx, actor, ids); err != nil {
		return nil, err
	}
	if err := scope.checkRelations(db); err != nil {
		return nil, err
	}
	holds, err := scope.checkEffects(db, pending, verify)
	if err != nil {
		return nil, err
	}
	if err := scope.checkBudgets(ctx, holds); err != nil {
		return nil, err
	}
	return scope, nil
}

// No inferred actor is safe for effects or history lacking an owning Run.
func checkScopeOrphans(db *gorm.DB) error {
	for _, table := range []string{models.KernelEffectRecord{}.TableName(), models.KernelStateHistoryRecord{}.TableName()} {
		var orphan bool
		query := "SELECT EXISTS (SELECT 1 FROM " + table + " AS child LEFT JOIN " + models.KernelRunRecord{}.TableName() + " AS owner ON owner.run_id=child.run_id WHERE owner.run_id IS NULL)"
		if err := db.Raw(query).Scan(&orphan).Error; err != nil {
			return err
		}
		if orphan {
			return kernel.ErrConflict
		}
	}
	return nil
}

func scopeParents(db *gorm.DB, actor kernel.ActorRef, owners map[string]kernel.CreationOwner, whole bool) (map[string]string, error) {
	threads := map[string]bool{}
	for id, o := range owners {
		if o.Actor != actor || o.TurnID != id || !o.Valid() {
			return nil, kernel.ErrConflict
		}
		threads[o.HostThreadID] = true
	}
	q := db.Model(&models.KernelRunRecord{}).Where("tenant_id=? AND actor_id=?", actor.TenantID, actor.ActorID)
	if !whole {
		q = q.Where("thread_id IN (?)", transaction.IDs(db, slices.Collect(maps.Keys(threads))))
	}
	var rows []struct{ RunID, ParentRunID, LogicalParentRunID string }
	if err := q.Select("run_id,parent_run_id,logical_parent_run_id").Find(&rows).Error; err != nil {
		return nil, err
	}
	parents := make(map[string]string, len(rows))
	for _, r := range rows {
		if !validScope(r.RunID) {
			return nil, kernel.ErrConflict
		}
		parents[r.RunID] = kernel.RunParentID(kernel.Run{ParentRunID: r.ParentRunID, LogicalParentRunID: r.LogicalParentRunID})
	}
	return parents, nil
}

func (s *ActorScope) lockRuns(ctx context.Context, actor kernel.ActorRef, parents map[string]string, owners map[string]kernel.CreationOwner) ([]models.KernelRunRecord, error) {
	var pending []models.KernelRunRecord
	for _, id := range s.runIDs {
		row, err := lockActorRun(ctx, s.tx, actor, id)
		if errors.Is(err, kernel.ErrNotFound) {
			return nil, kernel.ErrConflict
		}
		if err != nil {
			return nil, err
		}
		run := pgRun(row)
		o, ok := owners[run.BudgetScopeID]
		if !ok || run.Actor != actor || run.Thread.Kind != o.HostThreadKind || run.Thread.ID != o.HostThreadID ||
			!kernel.ValidRunBudgetBinding(run) || kernel.RunParentID(run) != parents[id] ||
			row.ExecutionLeaseID != "" || row.ExecutionOwner != "" || row.ExecutionExpiresAt != nil {
			return nil, kernel.ErrConflict
		}
		if p := parents[id]; p != "" && s.Runs[p].BudgetScopeID != run.BudgetScopeID {
			return nil, kernel.ErrConflict
		}
		if !kernelstore.Terminal(run.Status) || run.Frontier != "" || row.ExecutionQuarantineRevision != 0 {
			if run.Status != kernel.RunStatusRunning || run.Frontier == "" || run.Revision == 0 || row.ExecutionQuarantineRevision != run.Revision {
				return nil, kernel.ErrConflict
			}
			pending = append(pending, row)
		}
		s.Runs[id] = run
	}
	return pending, nil
}

func (s *ActorScope) checkRelations(db *gorm.DB) error {
	if len(s.runIDs) == 0 {
		return nil
	}
	ids := transaction.IDs(db, s.runIDs)
	var relations []models.RunRelationRecord
	if err := db.Where("parent_run_id IN (?) OR child_run_id IN (?)", ids, ids).Find(&relations).Error; err != nil {
		return err
	}
	for _, r := range relations {
		child, ok := s.Runs[r.ChildRunID]
		if !ok || s.Runs[r.ParentRunID].ID == "" || kernel.RunParentID(child) != r.ParentRunID {
			return kernel.ErrConflict
		}
	}
	return nil
}

func (s *ActorScope) checkEffects(db *gorm.DB, pending []models.KernelRunRecord, verify func(PendingRun) (budget.Reservation, error)) (map[string]budget.Reservation, error) {
	holds := map[string]budget.Reservation{}
	if len(s.runIDs) == 0 {
		return holds, nil
	}
	ids := transaction.IDs(db, s.runIDs)
	var outbox int64
	if err := db.Model(&models.KernelTransitionOutboxRecord{}).Where("run_id IN (?)", ids).Count(&outbox).Error; err != nil {
		return nil, err
	}
	if outbox != 0 {
		return nil, kernel.ErrConflict
	}
	var effects []models.KernelEffectRecord
	if err := db.Where("run_id IN (?) AND phase<>?", ids, kernel.EffectConsumed).Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).Order("id").Find(&effects).Error; err != nil {
		return nil, err
	}
	if len(effects) != len(pending) {
		return nil, kernel.ErrConflict
	}
	byID := make(map[string]kernel.Effect, len(effects))
	for _, e := range effects {
		byID[e.ID] = pgEffect(e)
	}
	for _, row := range pending {
		effect, ok := byID[row.Frontier]
		if !ok || effect.RunID != row.RunID || effect.Phase != kernel.EffectPending || len(effect.Outcome) != 0 || verify == nil {
			return nil, kernel.ErrConflict
		}
		snap, err := kernelSnapshotFrom(db, row)
		if err != nil {
			return nil, err
		}
		q := kernel.ExecutionQuarantine{RunID: row.RunID, Revision: row.ExecutionQuarantineRevision, Generation: row.ExecutionQuarantineGeneration, Reason: row.ExecutionQuarantineCode}
		hold, err := verify(PendingRun{Snapshot: snap, Effect: effect, Quarantine: q})
		if err != nil {
			return nil, err
		}
		if hold.RunID != row.RunID || hold.ID == "" {
			return nil, kernel.ErrConflict
		}
		holds[row.RunID] = hold
	}
	return holds, nil
}
