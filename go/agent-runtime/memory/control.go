package memory

import (
	"context"
	"encoding/json"
	"math"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

// Commit serializes the Run, original physical operation and usage proposal.
func (s *Store) Commit(ctx context.Context, id string, rev uint64, m kernel.StoreMutation, a kernel.CommitAuthority) (kernel.Snapshot, bool, error) {
	if s == nil || ctx == nil {
		return kernel.Snapshot{}, false, kernel.ErrInvalidInput
	}
	if e := a.Validate(id, rev, m); e != nil {
		return kernel.Snapshot{}, false, e
	}
	if e := ctx.Err(); e != nil {
		return kernel.Snapshot{}, false, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, e := s.snapshotLocked(id)
	if e != nil {
		return kernel.Snapshot{}, false, e
	}
	if current.Run.Revision != rev {
		return kernel.Snapshot{}, false, kernel.ErrConflict
	}
	if e = kernel.ValidateEffectCommit(current, m, a); e != nil {
		return kernel.Snapshot{}, false, e
	}
	native := s.runs[id].execution
	if !a.ReceiptOnly() && (a.Control == nil || a.Control.Kind != kernel.ControlCancel && a.Control.Kind != kernel.ControlDeadline) {
		if _, e = s.validateLiveRunOwners(ctx, current.Run); e != nil {
			return kernel.Snapshot{}, false, e
		}
	}
	if a.Control != nil {
		if e = kernel.ValidateControl(current, *a.Control, m, s.currentExecutionTime()); e != nil {
			return kernel.Snapshot{}, false, e
		}
		if native.epoch == math.MaxUint64 {
			return kernel.Snapshot{}, false, kernel.ErrExecutionConflict
		}
	} else if !a.ReceiptOnly() {
		if a.Lease == nil {
			if native.epoch > 0 || m.Ledger != nil || len(m.Effects) > 0 && !a.AllowsRemoteEffects(current.Run.Kind) {
				return kernel.Snapshot{}, false, kernel.ErrExecutionRequired
			}
		} else if !activeMemoryLease(native, *a.Lease, s.currentExecutionTime()) {
			return kernel.Snapshot{}, false, kernel.ErrExecutionConflict
		}
		if native.quarantineRev != 0 {
			return kernel.Snapshot{}, false, kernel.ErrExecutionQuarantined
		}
		if current.Run.Status != kernel.RunStatusRunning && !a.AllowsRemoteEffects(current.Run.Kind) {
			return kernel.Snapshot{}, false, kernel.ErrExecutionRequired
		}
		if _, e = s.validateLiveRunOwners(ctx, current.Run); e != nil {
			return kernel.Snapshot{}, false, e
		}
	}
	if a.Control != nil && terminal(m.Record.Run.Status) {
		open := make(map[string]kernel.Effect)
		for _, effect := range s.effects {
			if effect.RunID == id && effect.Phase != kernel.EffectConsumed {
				open[effect.ID] = effect
			}
		}
		if e = kernel.PlanStoppedEffects(&m, a, open); e != nil {
			return kernel.Snapshot{}, false, e
		}
	}
	changes := map[string]kernel.Effect{}
	for _, c := range m.Effects {
		if _, duplicate := changes[c.After.ID]; duplicate {
			return kernel.Snapshot{}, false, kernel.ErrInvalidInput
		}
		var old *kernel.Effect
		if v, ok := s.effects[c.After.ID]; ok {
			old = &v
		}
		if e = kernel.PlanEffect(old, c, id, a.ReceiptOnly()); e != nil {
			return kernel.Snapshot{}, false, e
		}
		changes[c.After.ID] = c.After
	}
	if m.Record.Run.Frontier != "" {
		v, ok := changes[m.Record.Run.Frontier]
		if !ok {
			v, ok = s.effects[m.Record.Run.Frontier]
		}
		if !ok || v.RunID != id || v.Phase == kernel.EffectConsumed {
			return kernel.Snapshot{}, false, kernel.ErrInvalidInput
		}
	}
	if terminal(m.Record.Run.Status) {
		for key, v := range s.effects {
			if next, ok := changes[key]; ok {
				v = next
			}
			if v.RunID == id && v.Phase != kernel.EffectConsumed {
				return kernel.Snapshot{}, false, kernel.ErrEffectPending
			}
		}
		for _, r := range s.runs {
			if (r.physical.Run.ParentRunID == id || r.physical.Run.LogicalParentRunID == id) && !terminal(r.physical.Run.Status) {
				return kernel.Snapshot{}, false, kernel.ErrChildExecutionBusy
			}
		}
	}
	out, e := s.applyLocked(ctx, id, rev, m, a.Control != nil)
	if e != nil {
		return kernel.Snapshot{}, false, e
	}
	for key, v := range changes {
		raw, _ := json.Marshal(v)
		var copied kernel.Effect
		_ = json.Unmarshal(raw, &copied)
		s.effects[key] = copied
	}
	revoked := a.Control != nil && native.epoch > 0
	if revoked {
		native.epoch++
		native.lease = kernel.ExecutionLease{}
		s.setExecutionLocked(id, native)
	}
	return out, revoked, nil
}

func terminal(s kernel.RunStatus) bool {
	return s == kernel.RunStatusCompleted || s == kernel.RunStatusCancelled || s == kernel.RunStatusFailed
}

func (s *Store) LoadEffect(ctx context.Context, id string) (kernel.Effect, error) {
	if e := ctx.Err(); e != nil {
		return kernel.Effect{}, e
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.effects[id]
	if !ok {
		return kernel.Effect{}, kernel.ErrNotFound
	}
	raw, _ := json.Marshal(v)
	var copy kernel.Effect
	e := json.Unmarshal(raw, &copy)
	return copy, e
}

func (s *Store) ListChildren(ctx context.Context, id string) ([]kernel.Snapshot, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []kernel.Snapshot
	for _, r := range s.runs {
		if r.physical.Run.ParentRunID == id || r.physical.Run.LogicalParentRunID == id {
			v, e := r.snapshot()
			if e != nil {
				return nil, e
			}
			out = append(out, cloneSnapshot(v))
		}
	}
	return out, nil
}
