package agent

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strings"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/internal/featurecontrol"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/jsoncontract"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

const (
	PauseCodeUserRequested       = "agent.user_paused"
	PauseCodeBrowserDisconnected = "agent.browser_disconnected"

	pauseReasonLimit          = 1024
	pendingSteeringBatchLimit = 16
)

var (
	ErrRunNotUserPaused     = errors.New("agent run is not paused by user")
	ErrRunNotPausable       = errors.New("agent run cannot be paused in its current status")
	ErrInvalidPauseRequest  = errors.New("invalid agent pause request")
	ErrInvalidResumeRequest = errors.New("invalid agent resume request")
)

// PauseRequest carries an optional stable pause code and human-readable reason.
type PauseRequest struct {
	Code   string `json:"code,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// ResumePausedRequest resumes a user-paused Run, optionally carrying a durable
// steering note applied immediately at a clean model boundary or queued until
// any in-flight tool batch finishes.
type ResumePausedRequest struct {
	SteeringNote string `json:"steeringNote,omitempty"`
	SteeringID   string `json:"steeringID,omitempty"`
}

// SteeringRecord persists a validated user steering note until it can be
// appended to state.Messages without violating tool-call transcript order.
type SteeringRecord struct {
	ID     string `json:"id,omitempty"`
	Text   string `json:"text"`
	Source string `json:"source"`
}

type pauseRequestState struct {
	Code   string `json:"code"`
	Reason string `json:"reason,omitempty"`
}

type appliedInputsEventData struct {
	Inputs []RunInput `json:"inputs"`
}

type userResumedEventData struct {
	SteeringID   string `json:"steeringID,omitempty"`
	SteeringNote string `json:"steeringNote,omitempty"`
}

func normalizePauseRequest(req PauseRequest) (string, string, error) {
	code := strings.TrimSpace(req.Code)
	if code == "" {
		code = PauseCodeUserRequested
	}
	if !validInputBinding(code) {
		return "", "", ErrInvalidPauseRequest
	}
	reason := strings.TrimSpace(req.Reason)
	if len(reason) > pauseReasonLimit || jsoncontract.ValidateCanonicalUTF8(reason) != nil {
		return "", "", ErrInvalidPauseRequest
	}
	return code, reason, nil
}

func normalizeResumePausedRequest(req ResumePausedRequest) (string, string, error) {
	note := strings.TrimSpace(req.SteeringNote)
	id := strings.TrimSpace(req.SteeringID)
	if note == "" {
		if id != "" {
			return "", "", ErrInvalidResumeRequest
		}
		return "", "", nil
	}
	if len(req.SteeringNote) > runInputTextLimit || jsoncontract.ValidateCanonicalUTF8(req.SteeringNote) != nil {
		return "", "", ErrInvalidResumeRequest
	}
	if id != "" && !validInputBinding(id) {
		return "", "", ErrInvalidResumeRequest
	}
	return req.SteeringNote, id, nil
}

func validPauseAndSteeringState(state runState) bool {
	if state.PauseRequest != nil {
		if !validInputBinding(state.PauseRequest.Code) || len(state.PauseRequest.Reason) > pauseReasonLimit ||
			jsoncontract.ValidateCanonicalUTF8(state.PauseRequest.Reason) != nil {
			return false
		}
	}
	if len(state.PausedReason) > pauseReasonLimit || jsoncontract.ValidateCanonicalUTF8(state.PausedReason) != nil {
		return false
	}
	if len(state.PendingSteering) > pendingSteeringBatchLimit {
		return false
	}
	for _, note := range state.PendingSteering {
		if note.ID != "" && !validInputBinding(note.ID) {
			return false
		}
		if strings.TrimSpace(note.Text) == "" || len(note.Text) > runInputTextLimit ||
			jsoncontract.ValidateCanonicalUTF8(note.Text) != nil {
			return false
		}
		if note.Source != "run_input" && note.Source != "resume_note" {
			return false
		}
	}
	return true
}

func hasActivePhysicalWork(snapshot kernel.Snapshot, state runState) bool {
	if snapshot.Run.Frontier != "" || state.ToolDispatchID != "" ||
		len(state.ToolReturns) != 0 || state.ExternalToolCancellation != nil {
		return true
	}
	if active, ok := activeModelInvocation(state); ok && active.DispatchAttempt != 0 {
		return true
	}
	return false
}

// Pause transitions an idle running Agent Run immediately into RunStatusPausedUser
// or records a durable PauseRequest when an in-flight model or tool frontier is
// active so the Run pauses cleanly at the next safe step boundary without
// dropping or replaying the in-flight effect.
func (runner *Runner) Pause(
	ctx context.Context, runID string, expectedRevision uint64, req PauseRequest,
) (kernel.Snapshot, error) {
	if runner == nil || strings.TrimSpace(runID) == "" || expectedRevision == 0 {
		return kernel.Snapshot{}, ErrInvalidPauseRequest
	}
	code, reason, err := normalizePauseRequest(req)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	snapshot, state, err := runner.loadState(ctx, runID)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	if snapshot.Run.Revision != expectedRevision {
		return kernel.Snapshot{}, kernel.ErrConflict
	}
	if snapshot.Run.Status != kernel.RunStatusRunning {
		return snapshot, ErrRunNotPausable
	}

	if hasActivePhysicalWork(snapshot, state) {
		if state.PauseRequest != nil && state.PauseRequest.Code == code && state.PauseRequest.Reason == reason {
			return snapshot, nil
		}
		state.PauseRequest = &pauseRequestState{Code: code, Reason: reason}
		encoded, encodeErr := encodeState(state)
		if encodeErr != nil {
			return kernel.Snapshot{}, encodeErr
		}
		proof := featurecontrol.Seal(runID, expectedRevision, string(kernel.ControlPause), code, encoded, snapshot.Checkpoint)
		updated, _, applyErr := runner.runtime.ApplyControl(ctx, runID, expectedRevision,
			kernel.ControlGuard{Kind: kernel.ControlPause, BlockedCode: code}, kernel.Mutation{
				Status: kernel.RunStatusRunning, State: encoded, Checkpoint: snapshot.Checkpoint,
				ErrorCode: snapshot.Run.ErrorCode, ErrorDetail: snapshot.Run.ErrorDetail,
				Events: []kernel.EventDraft{{Type: "agent.pause_requested", Message: reason}},
			}, proof)
		if applyErr == nil {
			runner.publishRunEvent(ctx, updated, EventRunPauseRequested, false)
		}
		return updated, applyErr
	}

	state.PauseRequest = nil
	state.PausedReason = reason
	encoded, err := encodeState(state)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	proof := featurecontrol.Seal(runID, expectedRevision, string(kernel.ControlPause), code, encoded, snapshot.Checkpoint)
	paused, _, err := runner.runtime.ApplyControl(ctx, runID, expectedRevision,
		kernel.ControlGuard{Kind: kernel.ControlPause, BlockedCode: code}, kernel.Mutation{
			Status: kernel.RunStatusPausedUser, State: encoded, Checkpoint: snapshot.Checkpoint,
			ErrorCode: code, ErrorDetail: reason,
			Events: []kernel.EventDraft{{Type: "agent.user_paused", Message: reason}},
		}, proof)
	if err == nil {
		runner.publishRunEvent(ctx, paused, EventRunPausedUser, false)
	}
	return paused, err
}

// ResumePaused transitions a user-paused Run back to RunStatusRunning and emits
// a durable wakeup. Optional SteeringNote is appended directly to Messages when
// at a clean model boundary, or queued in PendingSteering when paused inside a
// tool batch so tool transcript order remains valid.
func (runner *Runner) ResumePaused(
	ctx context.Context, runID string, expectedRevision uint64, req ResumePausedRequest,
) (kernel.Snapshot, error) {
	if runner == nil || strings.TrimSpace(runID) == "" || expectedRevision == 0 {
		return kernel.Snapshot{}, ErrInvalidResumeRequest
	}
	note, steeringID, err := normalizeResumePausedRequest(req)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	snapshot, state, err := runner.loadState(ctx, runID)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	if snapshot.Run.Revision != expectedRevision {
		return kernel.Snapshot{}, kernel.ErrConflict
	}
	if snapshot.Run.Status != kernel.RunStatusPausedUser {
		return snapshot, ErrRunNotUserPaused
	}
	if snapshot.Run.DeadlineAt != nil && !snapshot.Run.DeadlineAt.After(runner.clock.Now()) {
		return snapshot, kernel.ErrDeadline
	}
	blockedCode := strings.TrimSpace(snapshot.Run.ErrorCode)
	if blockedCode == "" {
		return snapshot, ErrRunNotUserPaused
	}

	state.PauseRequest = nil
	state.PausedReason = ""
	var eventData json.RawMessage
	if note != "" {
		canAppendNow := len(state.PendingCalls) == 0 && state.ToolDispatchID == "" &&
			state.deferredToolCount() == 0 && state.PendingApproval == nil &&
			state.ExternalToolCancellation == nil
		if canAppendNow {
			if _, active := activeModelInvocation(state); active {
				canAppendNow = false
			}
		}
		if canAppendNow {
			state.Messages = append(state.Messages, model.Message{Role: model.RoleUser, Content: model.TextParts(note)})
		} else {
			if len(state.PendingSteering) >= pendingSteeringBatchLimit {
				return snapshot, ErrInvalidResumeRequest
			}
			state.PendingSteering = append(state.PendingSteering, SteeringRecord{
				ID:     steeringID,
				Text:   note,
				Source: "resume_note",
			})
		}
		state.AppliedSteeringCount++
		eventData, err = json.Marshal(userResumedEventData{SteeringID: steeringID, SteeringNote: note})
		if err != nil {
			return kernel.Snapshot{}, err
		}
	}

	encoded, err := encodeState(state)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	proof := featurecontrol.Seal(runID, expectedRevision, string(kernel.ControlResume), blockedCode, encoded, snapshot.Checkpoint)
	running, _, err := runner.runtime.ApplyControl(ctx, runID, expectedRevision,
		kernel.ControlGuard{Kind: kernel.ControlResume, BlockedCode: blockedCode}, kernel.Mutation{
			Status: kernel.RunStatusRunning, State: encoded, Checkpoint: snapshot.Checkpoint,
			Events: []kernel.EventDraft{{
				Type:    "agent.user_resumed",
				Message: blockedCode,
				Data:    eventData,
				Wakeup:  true,
			}},
		}, proof)
	if err == nil {
		runner.publishRunEvent(ctx, running, EventRunResumed, false)
	}
	return running, err
}

// pauseForUserRequest commits the deferred pause at a clean step frontier
// (no pending effect, no active model invocation, no staged tool returns).
func (runner *Runner) pauseForUserRequest(
	ctx context.Context, snapshot kernel.Snapshot, state runState,
) (kernel.Snapshot, error) {
	req := state.PauseRequest
	if req == nil {
		return snapshot, nil
	}
	code, reason := req.Code, req.Reason
	if code == "" {
		code = PauseCodeUserRequested
	}
	state.PauseRequest = nil
	state.PausedReason = reason
	if state.ToolAdmission != nil && state.ToolAdmission.Phase == toolAdmissionUnsent {
		ready := *state.ToolAdmission
		ready.Phase = toolAdmissionAuthorized
		state.ToolAdmission = &ready
	}
	encoded, err := encodeState(state)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	paused, err := runner.commitNativeTransition(ctx, snapshot, kernel.Mutation{
		Status: kernel.RunStatusPausedUser, State: encoded, Checkpoint: snapshot.Checkpoint,
		ErrorCode: code, ErrorDetail: reason,
		Events: []kernel.EventDraft{{Type: "agent.user_paused", Message: reason}},
	})
	if err == nil {
		runner.publishRunEvent(ctx, paused, EventRunPausedUser, false)
	}
	return paused, err
}

// flushPendingSteering appends buffered steering notes (collected when resuming
// inside a tool batch) at the first clean model boundary.
func (runner *Runner) flushPendingSteering(
	ctx context.Context, snapshot kernel.Snapshot, state runState,
) (kernel.Snapshot, runState, bool, error) {
	if len(state.PendingSteering) == 0 {
		return snapshot, state, false, nil
	}
	for _, note := range state.PendingSteering {
		state.Messages = append(state.Messages, model.Message{Role: model.RoleUser, Content: model.TextParts(note.Text)})
	}
	state.PendingSteering = nil
	encoded, err := encodeState(state)
	if err != nil {
		return snapshot, state, false, err
	}
	next, err := runner.commitNativeTransition(ctx, snapshot, kernel.Mutation{
		Status: kernel.RunStatusRunning, State: encoded, Checkpoint: snapshot.Checkpoint,
		Events: []kernel.EventDraft{{
			Type:     "agent.steering_flushed",
			Message:  "Pending user steering applied at model boundary",
			Wakeup:   true,
			WakeupAt: agentWakeupAt(runner.clock.Now()),
		}},
	})
	return next, state, true, err
}

// pauseUnsentTool parks a pre-dispatch refused tool call (such as a disconnected
// browser transport) into RunStatusPausedUser without charging tool budget.
func (r *Runner) pauseUnsentTool(
	ctx context.Context, s kernel.Snapshot, state runState, call tools.Call, code, message string,
) (kernel.Snapshot, bool, error) {
	code, reason, err := normalizePauseRequest(PauseRequest{Code: code, Reason: message})
	if err != nil {
		code = PauseCodeBrowserDisconnected
		reason = strings.TrimSpace(message)
		if len(reason) > pauseReasonLimit {
			reason = reason[:pauseReasonLimit]
		}
	}
	q := tools.ExecutionRequest{RunID: s.Run.ID, Call: tools.CloneCall(call)}
	for attempt := 0; attempt < 8; attempt++ {
		effect, loadErr := r.loadOriginalToolEffect(ctx, s, state, q)
		if loadErr != nil || s.Run.Frontier != effect.ID || effect.Phase != kernel.EffectPending {
			return s, true, errors.Join(ErrToolOutcomeUnknown, loadErr)
		}
		plan, planErr := r.planUnsentTool(ctx, s, state, call)
		if planErr != nil {
			if errors.Is(planErr, budget.ErrLedgerConflict) {
				continue
			}
			return s, true, planErr
		}
		nextState := state
		nextState.ToolRequeues = maps.Clone(state.ToolRequeues)
		if markErr := nextState.markUnsentTool(call); markErr != nil {
			return s, true, markErr
		}
		closed := effect
		closed.Phase = kernel.EffectConsumed
		closed.Outcome = json.RawMessage(`{"disposition":"not_sent"}`)

		if nextState.ToolDispatchID == "" && nextState.deferredToolCount() == 0 {
			if nextState.ToolAdmission != nil && nextState.ToolAdmission.Phase == toolAdmissionUnsent {
				ready := *nextState.ToolAdmission
				ready.Phase = toolAdmissionAuthorized
				nextState.ToolAdmission = &ready
			}
			nextState.PauseRequest = nil
			nextState.PausedReason = reason
			encoded, encodeErr := encodeState(nextState)
			if encodeErr != nil {
				return s, true, encodeErr
			}
			paused, commitErr := r.applyOperationChanges(ctx, s, kernel.Mutation{
				Ledger: plan, Status: kernel.RunStatusPausedUser, State: encoded, Checkpoint: s.Checkpoint,
				ErrorCode: code, ErrorDetail: reason,
				Events: []kernel.EventDraft{
					{Type: "tool.admission_unsent", Message: call.ID},
					{Type: "agent.user_paused", Message: reason},
				},
			}, []kernel.EffectChange{{Before: &effect, After: closed}}, "", false)
			if commitErr == nil {
				r.publishRunEvent(ctx, paused, EventRunPausedUser, false)
				return paused, true, nil
			}
			if errors.Is(commitErr, budget.ErrLedgerConflict) {
				continue
			}
			if !errors.Is(commitErr, kernel.ErrConflict) && !errors.Is(commitErr, kernel.ErrExecutionConflict) {
				return s, true, commitErr
			}
			// Lease was revoked concurrently (for example by ControlPause). Reload
			// and fall back to a receiptOnly unsent commit carrying PauseRequest so
			// the subsequent wakeup finishes transitioning into paused_user.
			latest, reloadErr := r.runtime.Load(ctx, s.Run.ID)
			if reloadErr != nil {
				return s, true, errors.Join(commitErr, reloadErr)
			}
			latestState, decodeErr := decodeState(latest.State)
			if decodeErr != nil || latest.Run.Status != kernel.RunStatusRunning ||
				latest.Run.Frontier != effect.ID || latestState.ToolDispatchID != call.ID {
				return s, true, commitErr
			}
			s, state = latest, latestState
		}

		fallbackState := state
		fallbackState.ToolRequeues = maps.Clone(state.ToolRequeues)
		if markErr := fallbackState.markUnsentTool(call); markErr != nil {
			return s, true, markErr
		}
		fallbackState.PauseRequest = &pauseRequestState{Code: code, Reason: reason}
		encoded, encodeErr := encodeState(fallbackState)
		if encodeErr != nil {
			return s, true, encodeErr
		}
		frontier := ""
		if fallbackState.ToolDispatchID != "" {
			frontier = fallbackState.toolEffectID(s.Run.ID, fallbackState.ToolDispatchID)
		}
		parked, commitErr := r.applyOperationChanges(ctx, s, kernel.Mutation{
			Ledger: plan, Status: s.Run.Status, State: encoded, Checkpoint: s.Checkpoint,
			Events: []kernel.EventDraft{unsentToolEvent(call, r.clock.Now())},
		}, []kernel.EffectChange{{Before: &effect, After: closed}}, frontier, true)
		if commitErr != nil {
			if errors.Is(commitErr, budget.ErrLedgerConflict) {
				continue
			}
			return s, true, commitErr
		}
		return parked, true, nil
	}
	return s, true, budget.ErrLedgerConflict
}

// retryReceiptConflictReload reloads the authoritative snapshot when a concurrent
// ControlPause (setting PauseRequest) bumped the revision while a physical model
// or tool call was already in flight, verifying the exact original effect frontier
// is still pending before retrying receiptOnly persistence.
func (r *Runner) reloadForReceiptConflict(ctx context.Context, runID, frontierID string) (kernel.Snapshot, runState, bool) {
	latest, err := r.runtime.Load(ctx, runID)
	if err != nil || latest.Run.Status != kernel.RunStatusRunning || latest.Run.Frontier != frontierID {
		return kernel.Snapshot{}, runState{}, false
	}
	latestState, err := decodeState(latest.State)
	if err != nil {
		return kernel.Snapshot{}, runState{}, false
	}
	return latest, latestState, true
}

func marshalAppliedInputsEventData(inputs []RunInput) json.RawMessage {
	raw, err := json.Marshal(appliedInputsEventData{Inputs: inputs})
	if err != nil {
		return nil
	}
	return raw
}
