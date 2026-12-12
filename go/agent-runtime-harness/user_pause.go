package harness

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

// PauseTurn pauses an active top-level Agent within a frozen Harness Turn,
// transitioning immediately into TurnPausedUser when no physical frontier is
// active or recording a durable pause request until the in-flight step settles.
func (runner *Runner) PauseTurn(
	ctx context.Context, turnID string, expectedTurnRevision uint64, req agent.PauseRequest,
) (Snapshot, error) {
	if runner == nil || runner.runtime == nil || runner.store == nil || runner.agent == nil ||
		strings.TrimSpace(turnID) == "" || expectedTurnRevision == 0 {
		return Snapshot{}, ErrInvalidRequest
	}
	turn, err := loadVerifiedTurn(ctx, runner.store, strings.TrimSpace(turnID))
	if err != nil {
		return Snapshot{}, err
	}
	if turn.Status != TurnRunning || turn.Revision != expectedTurnRevision {
		return Snapshot{}, ErrConflict
	}
	invocation, err := loadTopLevelInvocation(ctx, runner.store, turn.ID)
	if err != nil {
		return Snapshot{}, err
	}
	if invocation.ParentItemID != "" ||
		invocation.Status != InvocationRunning || invocation.ExecutionRefID == "" {
		return Snapshot{}, ErrConflict
	}
	session, err := loadVerifiedSession(ctx, runner.store, turn.SessionID)
	if err != nil {
		return Snapshot{}, err
	}
	current, err := runner.runtime.Load(ctx, invocation.ExecutionRefID)
	if err != nil {
		return Snapshot{}, err
	}
	if current.Run.Actor != session.Actor || current.Run.Kind != agent.RunKind ||
		current.Run.Status != kernel.RunStatusRunning {
		return Snapshot{}, ErrConflict
	}
	if err = runner.requireFrozenAdmission(ctx, turn); err != nil {
		return Snapshot{}, err
	}
	if err = validateRootRuntimeOwnership(invocation, current); err != nil {
		return Snapshot{}, err
	}
	paused, err := runner.agent.Pause(ctx, current.Run.ID, current.Run.Revision, req)
	if err != nil {
		switch {
		case errors.Is(err, kernel.ErrConflict), errors.Is(err, agent.ErrRunNotPausable), errors.Is(err, kernel.ErrEffectPending):
			return Snapshot{}, errors.Join(ErrConflict, err)
		case errors.Is(err, agent.ErrInvalidPauseRequest):
			return Snapshot{}, errors.Join(ErrInvalidRequest, err)
		default:
			return Snapshot{}, err
		}
	}
	return runner.syncRuntimeSnapshotWithRetry(ctx, turn, invocation, paused)
}

// ResumePausedTurn resumes a user-paused top-level Agent within the same frozen
// Harness Turn, optionally attaching a durable steering note.
func (runner *Runner) ResumePausedTurn(
	ctx context.Context, turnID string, expectedTurnRevision uint64, req agent.ResumePausedRequest,
) (Snapshot, error) {
	if runner == nil || runner.runtime == nil || runner.store == nil || runner.agent == nil ||
		strings.TrimSpace(turnID) == "" || expectedTurnRevision == 0 {
		return Snapshot{}, ErrInvalidRequest
	}
	turn, err := loadVerifiedTurn(ctx, runner.store, strings.TrimSpace(turnID))
	if err != nil {
		return Snapshot{}, err
	}
	if turn.Status != TurnPausedUser || turn.Revision != expectedTurnRevision {
		return Snapshot{}, ErrConflict
	}
	invocation, err := loadTopLevelInvocation(ctx, runner.store, turn.ID)
	if err != nil {
		return Snapshot{}, err
	}
	if invocation.ParentItemID != "" ||
		invocation.Status != InvocationPausedUser || invocation.ExecutionRefID == "" {
		return Snapshot{}, ErrConflict
	}
	session, err := loadVerifiedSession(ctx, runner.store, turn.SessionID)
	if err != nil {
		return Snapshot{}, err
	}
	current, err := runner.runtime.Load(ctx, invocation.ExecutionRefID)
	if err != nil {
		return Snapshot{}, err
	}
	if current.Run.Actor != session.Actor || current.Run.Kind != agent.RunKind ||
		current.Run.Status != kernel.RunStatusPausedUser {
		return Snapshot{}, ErrConflict
	}
	if err = runner.requireFrozenAdmission(ctx, turn); err != nil {
		return Snapshot{}, err
	}
	if err = runner.checkNativeTurnBudget(ctx, turn.ID); err != nil {
		return Snapshot{}, err
	}
	if err = validateRootRuntimeOwnership(invocation, current); err != nil {
		return Snapshot{}, err
	}
	if err = runner.requireInvocationRootModelOutputCeiling(ctx, invocation); err != nil {
		return Snapshot{}, err
	}
	if err = runner.originalNativeCommand(ctx, invocation); err != nil {
		return Snapshot{}, errors.Join(ErrConflict, err)
	}
	resumed, err := runner.agent.ResumePaused(ctx, current.Run.ID, current.Run.Revision, req)
	if err != nil {
		switch {
		case errors.Is(err, kernel.ErrConflict), errors.Is(err, agent.ErrRunNotUserPaused):
			return Snapshot{}, errors.Join(ErrConflict, err)
		case errors.Is(err, agent.ErrInvalidResumeRequest), errors.Is(err, kernel.ErrDeadline):
			return Snapshot{}, errors.Join(ErrInvalidRequest, err)
		default:
			return Snapshot{}, err
		}
	}
	return runner.syncRuntimeSnapshotWithRetry(ctx, turn, invocation, resumed)
}

type steeringItemPayload struct {
	Source     string `json:"source"`
	InputID    string `json:"inputID,omitempty"`
	SteeringID string `json:"steeringID,omitempty"`
	Sequence   uint64 `json:"sequence,omitempty"`
	Text       string `json:"text"`
}

// recordUserSteeringItems projects applied mid-run inputs and resume steering
// notes from durable Kernel events into deduplicated ItemUserSteering records.
func (runner *Runner) recordUserSteeringItems(
	ctx context.Context,
	turn Turn,
	invocation Invocation,
	runtimeSnapshot kernel.Snapshot,
) error {
	if runtimeSnapshot.Run.Kind != agent.RunKind || runtimeSnapshot.Run.ID == "" {
		return nil
	}
	view, err := agent.ViewState(runtimeSnapshot)
	if err != nil {
		return err
	}
	if view.InputCursor == 0 && view.AppliedSteeringCount == 0 {
		return nil
	}
	afterSeq := int64(0)
	for {
		events, listErr := runner.runtime.ListEvents(ctx, runtimeSnapshot.Run.ID, afterSeq, 128)
		if listErr != nil {
			return listErr
		}
		if len(events) == 0 {
			return nil
		}
		for _, ev := range events {
			if ev.Seq > afterSeq {
				afterSeq = ev.Seq
			}
			if len(ev.Data) == 0 {
				continue
			}
			switch ev.Type {
			case "agent.input_applied":
				var applied struct {
					Inputs []agent.RunInput `json:"inputs"`
				}
				if json.Unmarshal(ev.Data, &applied) != nil {
					continue
				}
				for _, in := range applied.Inputs {
					if strings.TrimSpace(in.Text) == "" {
						continue
					}
					raw, marshalErr := json.Marshal(steeringItemPayload{
						Source:   "run_input",
						InputID:  in.ID,
						Sequence: in.Sequence,
						Text:     in.Text,
					})
					if marshalErr != nil {
						return marshalErr
					}
					ts := ev.CreatedAt.UTC()
					if ts.IsZero() {
						ts = runner.clock.Now().UTC()
					}
					if _, appendErr := appendItemFact(ctx, runner.store, runner.turnFeed, Item{
						ID:           stableID("hsteer", turn.ID, runtimeSnapshot.Run.ID, "input", strconv.FormatUint(in.Sequence, 10), in.ID),
						TurnID:       turn.ID,
						Kind:         ItemUserSteering,
						Status:       ItemCompleted,
						RunID:        runtimeSnapshot.Run.ID,
						InvocationID: invocation.ID,
						Payload:      raw,
						CreatedAt:    ts,
						UpdatedAt:    ts,
					}); appendErr != nil {
						return appendErr
					}
				}
			case "agent.user_resumed":
				var resumed struct {
					SteeringID   string `json:"steeringID,omitempty"`
					SteeringNote string `json:"steeringNote,omitempty"`
				}
				if json.Unmarshal(ev.Data, &resumed) != nil || strings.TrimSpace(resumed.SteeringNote) == "" {
					continue
				}
				raw, marshalErr := json.Marshal(steeringItemPayload{
					Source:     "resume_note",
					SteeringID: resumed.SteeringID,
					Text:       resumed.SteeringNote,
				})
				if marshalErr != nil {
					return marshalErr
				}
				ts := ev.CreatedAt.UTC()
				if ts.IsZero() {
					ts = runner.clock.Now().UTC()
				}
				if _, appendErr := appendItemFact(ctx, runner.store, runner.turnFeed, Item{
					ID:           stableID("hsteer", turn.ID, runtimeSnapshot.Run.ID, "resume", strconv.FormatInt(ev.Seq, 10), resumed.SteeringID),
					TurnID:       turn.ID,
					Kind:         ItemUserSteering,
					Status:       ItemCompleted,
					RunID:        runtimeSnapshot.Run.ID,
					InvocationID: invocation.ID,
					Payload:      raw,
					CreatedAt:    ts,
					UpdatedAt:    ts,
				}); appendErr != nil {
					return appendErr
				}
			}
		}
		if len(events) < 128 {
			return nil
		}
	}
}
