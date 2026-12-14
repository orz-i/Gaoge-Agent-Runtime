package harness

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

// PauseTurn pauses the original root immediately or at its next safe boundary.
func (r *Runner) PauseTurn(ctx context.Context, id string, revision uint64, req agent.PauseRequest) (Snapshot, error) {
	return r.controlUserPause(ctx, id, revision, req, nil)
}

// ResumePausedTurn resumes the same frozen attempt with optional steering.
func (r *Runner) ResumePausedTurn(ctx context.Context, id string, revision uint64, req agent.ResumePausedRequest) (Snapshot, error) {
	return r.controlUserPause(ctx, id, revision, agent.PauseRequest{}, &req)
}

func (r *Runner) controlUserPause(ctx context.Context, id string, revision uint64, pause agent.PauseRequest, resume *agent.ResumePausedRequest) (Snapshot, error) {
	id = strings.TrimSpace(id)
	if r == nil || r.runtime == nil || r.store == nil || r.agent == nil || id == "" || revision == 0 {
		return Snapshot{}, ErrInvalidRequest
	}
	status := TurnRunning
	if resume != nil {
		status = TurnPausedUser
	}
	turn, err := loadVerifiedTurn(ctx, r.store, id)
	if err != nil {
		return Snapshot{}, err
	}
	// The root can already be executing before its first Harness projection.
	accepted := resume == nil && turn.Status == TurnAccepted
	if turn.Revision != revision || (turn.Status != status && !accepted) {
		return Snapshot{}, ErrConflict
	}
	inv, err := loadTopLevelInvocation(ctx, r.store, turn.ID)
	if err != nil {
		return Snapshot{}, err
	}
	validStatus := inv.Status == InvocationStatus(status) || (accepted && inv.Status == InvocationAccepted)
	if inv.ParentItemID != "" || inv.ExecutionRefID == "" || !validStatus {
		return Snapshot{}, ErrConflict
	}
	session, err := loadVerifiedSession(ctx, r.store, turn.SessionID)
	if err != nil {
		return Snapshot{}, err
	}
	current, err := r.runtime.Load(ctx, inv.ExecutionRefID)
	if resume == nil && errors.Is(err, kernel.ErrNotFound) {
		return Snapshot{}, errors.Join(ErrConflict, err)
	}
	if err != nil {
		return Snapshot{}, err
	}
	run := current.Run
	if run.Actor != session.Actor || run.Kind != agent.RunKind || run.Status != kernel.RunStatus(status) {
		return Snapshot{}, ErrConflict
	}
	if err = r.requireFrozenAdmission(ctx, turn); err != nil {
		return Snapshot{}, err
	}
	if resume != nil {
		if err = r.checkNativeTurnBudget(ctx, turn.ID); err != nil {
			return Snapshot{}, err
		}
	}
	if err = validateRootRuntimeOwnership(inv, current); err != nil {
		return Snapshot{}, err
	}
	if resume == nil {
		current, err = r.agent.Pause(ctx, run.ID, run.Revision, pause)
	} else {
		if err = r.requireInvocationRootModelOutputCeiling(ctx, inv); err != nil {
			return Snapshot{}, err
		}
		if err = r.originalNativeCommand(ctx, inv); err != nil {
			return Snapshot{}, errors.Join(ErrConflict, err)
		}
		current, err = r.agent.ResumePaused(ctx, run.ID, run.Revision, *resume)
	}
	switch {
	case err == nil:
		return r.syncRuntimeSnapshotWithRetry(ctx, turn, inv, current)
	case errors.Is(err, kernel.ErrConflict), errors.Is(err, agent.ErrRunNotPausable), errors.Is(err, agent.ErrRunNotUserPaused), resume == nil && errors.Is(err, kernel.ErrEffectPending):
		return Snapshot{}, errors.Join(ErrConflict, err)
	case errors.Is(err, agent.ErrInvalidPauseRequest), errors.Is(err, agent.ErrInvalidResumeRequest), resume != nil && errors.Is(err, kernel.ErrDeadline):
		return Snapshot{}, errors.Join(ErrInvalidRequest, err)
	}
	return Snapshot{}, err
}

type steeringItemPayload struct {
	Source     string `json:"source"`
	InputID    string `json:"inputID,omitempty"`
	SteeringID string `json:"steeringID,omitempty"`
	Sequence   uint64 `json:"sequence,omitempty"`
	Text       string `json:"text"`
}

// The cursor is a bounded Runner-local optimization. Each attempt gets a new
// Run ID. After eviction or restart, immutable Item IDs make replay idempotent.
type steeringCursors struct {
	mu    sync.Mutex
	heads map[string]int64
}

func (c *steeringCursors) advance(runID string, seq int64) int64 {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if seq > c.heads[runID] {
		if len(c.heads) >= 4096 && c.heads[runID] == 0 {
			for old := range c.heads {
				delete(c.heads, old)
				break
			}
		}
		c.heads[runID] = seq
	}
	return c.heads[runID]
}

func (r *Runner) recordUserSteeringItems(ctx context.Context, inv Invocation, head int64, view agent.View) error {
	runID := inv.ExecutionRefID
	if view.InputCursor == 0 && view.AppliedSteeringCount == 0 {
		r.steering.advance(runID, head)
		return nil
	}
	after := r.steering.advance(runID, 0)
	// A failed or partially acknowledged batch must replay its whole event.
	defer func() { r.steering.advance(runID, after) }()
	for after < head {
		events, err := r.runtime.ListEvents(ctx, runID, after, int(min(128, head-after)))
		if err != nil {
			return err
		}
		if len(events) == 0 {
			return ErrConflict
		}
		for _, ev := range events {
			if ev.Seq != after+1 || ev.Seq > head {
				return ErrConflict
			}
			if err := r.projectSteeringEvent(ctx, inv, ev); err != nil {
				return err
			}
			after = ev.Seq
		}
	}
	return nil
}

func (r *Runner) projectSteeringEvent(ctx context.Context, inv Invocation, ev kernel.Event) error {
	if len(ev.Data) == 0 {
		return nil
	}
	appendNote := func(kind string, seq uint64, id string, p steeringItemPayload) error {
		if strings.TrimSpace(p.Text) == "" {
			return nil
		}
		raw, err := json.Marshal(p)
		if err != nil {
			return err
		}
		ts := ev.CreatedAt.UTC()
		if ts.IsZero() {
			ts = r.clock.Now().UTC()
		}
		_, err = appendItemFact(ctx, r.store, r.turnFeed, Item{
			ID:     stableID("hsteer", inv.TurnID, inv.ExecutionRefID, kind, uintString(seq), id),
			TurnID: inv.TurnID, Kind: ItemUserSteering, Status: ItemCompleted, RunID: inv.ExecutionRefID,
			InvocationID: inv.ID, Payload: raw, CreatedAt: ts, UpdatedAt: ts,
		})
		return err
	}
	switch ev.Type {
	case "agent.input_applied":
		var applied struct {
			Inputs []agent.RunInput `json:"inputs"`
		}
		if json.Unmarshal(ev.Data, &applied) == nil {
			for _, in := range applied.Inputs {
				p := steeringItemPayload{Source: "run_input", InputID: in.ID, Sequence: in.Sequence, Text: in.Text}
				if err := appendNote("input", in.Sequence, in.ID, p); err != nil {
					return err
				}
			}
		}
	case "agent.user_resumed":
		var req agent.ResumePausedRequest
		if json.Unmarshal(ev.Data, &req) == nil {
			return appendNote("resume", uint64(ev.Seq), req.SteeringID, steeringItemPayload{Source: "resume_note", SteeringID: req.SteeringID, Text: req.SteeringNote})
		}
	}
	return nil
}
