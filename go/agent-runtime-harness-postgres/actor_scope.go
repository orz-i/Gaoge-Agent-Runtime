package harnesspostgres

import (
	"context"
	"maps"
	"slices"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/internal/harnessstore"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/internal/transaction"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ScopeOwner derives both immutable native keys from the host admission.
func ScopeOwner(actor kernel.ActorRef, thread, turn harness.HostRef) (kernel.CreationOwner, error) {
	session, err := harness.SessionID(thread)
	if err != nil {
		return kernel.CreationOwner{}, err
	}
	id, err := harness.TurnID(session, turn)
	if err != nil {
		return kernel.CreationOwner{}, err
	}
	owner := kernel.CreationOwner{Actor: actor, SessionID: session, TurnID: id, HostThreadKind: thread.Kind, HostThreadID: thread.ID, HostTurnKind: turn.Kind, HostTurnID: turn.ID}
	if !owner.Valid() {
		return kernel.CreationOwner{}, kernel.ErrConflict
	}
	return owner, nil
}

// ActorScope carries only the keys selected under the caller's transaction.
// The host retains responsibility for deciding which admissions are eligible.
type ActorScope struct {
	Turns               []harness.Turn
	Invocations         []harness.Invocation
	tx                  *gorm.DB
	sessionIDs, turnIDs []string
	verified            bool
	actor               kernel.ActorRef
}

// LockActorScope locks the selected Sessions and then every Turn under them
// in ID order. Whole-actor erasure must account for otherwise orphaned sessions.
func LockActorScope(ctx context.Context, tx *gorm.DB, actor kernel.ActorRef, owners map[string]kernel.CreationOwner, whole bool) (*ActorScope, error) {
	if err := transaction.Require(ctx, tx); err != nil {
		return nil, err
	}
	if actor.TenantID == "" || actor.ActorID == "" {
		return nil, kernel.ErrInvalidInput
	}
	threads := map[string]harness.HostRef{}
	for id, o := range owners {
		if id != o.TurnID || o.Actor != actor || !o.Valid() {
			return nil, kernel.ErrConflict
		}
		threads[o.SessionID] = harness.HostRef{Kind: o.HostThreadKind, ID: o.HostThreadID}
	}
	scope := &ActorScope{tx: tx, actor: actor, sessionIDs: slices.Sorted(maps.Keys(threads)), turnIDs: slices.Sorted(maps.Keys(owners))}
	db := tx.WithContext(ctx)
	var sessions []harnessstore.SessionRecord
	query := db.Where("tenant_id=? AND actor_id=?", actor.TenantID, actor.ActorID)
	if !whole {
		query = query.Where("id IN (?)", transaction.IDs(tx, scope.sessionIDs))
	}
	if err := query.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).Order("id").Find(&sessions).Error; err != nil {
		return nil, err
	}
	if len(sessions) != len(threads) {
		return nil, kernel.ErrConflict
	}
	for _, row := range sessions {
		if want, ok := threads[row.ID]; !ok || want.Kind != row.HostThreadKind || want.ID != row.HostThreadID {
			return nil, kernel.ErrConflict
		}
	}
	if err := scope.lockTurns(db, actor, owners); err != nil {
		return nil, err
	}
	return scope, nil
}

func (s *ActorScope) lockTurns(db *gorm.DB, actor kernel.ActorRef, owners map[string]kernel.CreationOwner) error {
	if len(s.turnIDs) == 0 {
		return nil
	}
	var turns []harnessstore.TurnRecord
	if err := db.Where("session_id IN (?)", transaction.IDs(db, s.sessionIDs)).
		Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).Order("id").Find(&turns).Error; err != nil {
		return err
	}
	if len(turns) != len(owners) {
		return kernel.ErrConflict
	}
	for _, row := range turns {
		turn := harnessstore.TurnFromRecord(row)
		want, ok := owners[row.ID]
		if !ok || want.SessionID != turn.SessionID {
			return kernel.ErrConflict
		}
		actual, err := ScopeOwner(actor, harness.HostRef{Kind: want.HostThreadKind, ID: want.HostThreadID}, turn.HostTurn)
		if err != nil || actual != want {
			return kernel.ErrConflict
		}
		s.Turns = append(s.Turns, turn)
	}
	var waiting int64
	if err := db.Model(&harnessstore.InteractionRecord{}).Where("turn_id IN (?) AND status=?", transaction.IDs(db, s.turnIDs), "waiting").Count(&waiting).Error; err != nil {
		return err
	}
	if waiting != 0 {
		return kernel.ErrConflict
	}
	var rows []harnessstore.InvocationRecord
	if err := db.Where("turn_id IN (?)", transaction.IDs(db, s.turnIDs)).Order("id").Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		inv, err := harnessstore.InvocationFromRecord(row)
		if err != nil {
			return kernel.ErrConflict
		}
		s.Invocations = append(s.Invocations, inv)
	}
	return nil
}

// VerifyRuns closes the locked Invocation set over current and original
// physical attempts. A relation index cannot stand in for retry evidence.
func (s *ActorScope) VerifyRuns(ctx context.Context, runs map[string]kernel.Run) error {
	if s == nil || s.tx == nil {
		return gorm.ErrInvalidTransaction
	}
	s.verified = false
	owned := make(map[string]bool, len(runs))
	for _, inv := range s.Invocations {
		if inv.ExecutionRefID != "" {
			if run, ok := runs[inv.ExecutionRefID]; !ok || run.BudgetScopeID != inv.TurnID {
				return kernel.ErrConflict
			}
			owned[inv.ExecutionRefID] = true
		}
		if inv.ParentItemID == "" && inv.Attempt > 1 {
			if err := s.verifyAttempts(ctx, inv, runs, owned); err != nil {
				return err
			}
		}
	}
	for id, run := range runs {
		if run.ID != id || run.Actor != s.actor || (!owned[id] && runs[run.LogicalParentRunID].ID == "") {
			return kernel.ErrConflict
		}
	}
	if len(s.turnIDs) > 0 && len(runs) == 0 {
		return kernel.ErrConflict
	}
	s.verified = true
	return nil
}

func (s *ActorScope) verifyAttempts(ctx context.Context, inv harness.Invocation, runs map[string]kernel.Run, owned map[string]bool) error {
	current, exists := runs[inv.ExecutionRefID]
	if !exists || kernel.RunParentID(current) != "" || inv.Attempt > len(runs) {
		return kernel.ErrConflict
	}
	var facts []harnessstore.ItemRecord
	if err := s.tx.WithContext(ctx).Where("turn_id=? AND parent_item_id=?", inv.TurnID, harness.RootRetryTransitionParentItemID).
		Order("seq").Limit(inv.Attempt).Find(&facts).Error; err != nil {
		return err
	}
	if len(facts) != inv.Attempt-1 {
		return kernel.ErrConflict
	}
	prev := harness.Invocation{ID: inv.ID, TurnID: inv.TurnID, InputHash: inv.InputHash, ExecutionRefID: harness.AgentExecutionRefID(inv.ID), Attempt: 1}
	for _, fact := range facts {
		run := runs[prev.ExecutionRefID]
		if run.ID == "" || owned[run.ID] || kernel.RunParentID(run) != "" || run.Thread != current.Thread || run.BudgetScopeID != inv.TurnID {
			return kernel.ErrConflict
		}
		prev.Status = harness.InvocationStatus(run.Status)
		expected, err := harness.RootRetryTransitionFact(prev, fact.RunID, fact.CreatedAt)
		if err != nil || expected.ID != fact.ID || expected.InvocationID != fact.InvocationID || string(expected.Kind) != fact.Kind ||
			string(expected.Status) != fact.Status || string(expected.Payload) != fact.PayloadJSON {
			return kernel.ErrConflict
		}
		owned[run.ID] = true
		prev.ExecutionRefID = fact.RunID
		prev.Attempt++
	}
	if prev.ExecutionRefID != current.ID {
		return kernel.ErrConflict
	}
	return nil
}
