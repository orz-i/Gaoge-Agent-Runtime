package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/internal/featurecontrol"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/jsoncontract"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

const (
	PauseCodeUserRequested       = "agent.user_paused"
	PauseCodeBrowserDisconnected = "agent.browser_disconnected"

	pauseReasonLimit = 1024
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
	id := strings.TrimSpace(req.SteeringID)
	if strings.TrimSpace(req.SteeringNote) == "" && id == "" {
		return "", "", nil
	}
	if !validSteering(id, req.SteeringNote) {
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
	if len(state.PendingSteering) > runInputBatchLimit {
		return false
	}
	for _, note := range state.PendingSteering {
		if !validSteering(note.ID, note.Text) || note.Source != "run_input" && note.Source != "resume_note" {
			return false
		}
	}
	return true
}

func (r *Runner) applyPauseControl(ctx context.Context, s kernel.Snapshot, kind kernel.ControlKind, code string, m kernel.Mutation, event string) (kernel.Snapshot, error) {
	proof := featurecontrol.Seal(s.Run.ID, s.Run.Revision, string(kind), code, m.State, s.Checkpoint)
	next, _, err := r.runtime.ApplyControl(ctx, s.Run.ID, s.Run.Revision, kernel.ControlGuard{Kind: kind, BlockedCode: code}, m, proof)
	if err == nil {
		r.publishRunEvent(ctx, next, event, false)
	}
	return next, err
}

func (s *runState) userPauseMutation(snapshot kernel.Snapshot, req PauseRequest) (kernel.Mutation, error) {
	s.PauseRequest = nil
	s.PausedReason = req.Reason
	encoded, err := encodeState(*s)
	return kernel.Mutation{Status: kernel.RunStatusPausedUser, State: encoded, Checkpoint: snapshot.Checkpoint,
		ErrorCode: req.Code, ErrorDetail: req.Reason, Events: []kernel.EventDraft{{Type: "agent.user_paused", Message: req.Reason}}}, err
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

	req = PauseRequest{Code: code, Reason: reason}
	active, ok := activeModelInvocation(state)
	if snapshot.Run.Frontier != "" || state.ToolDispatchID != "" || len(state.ToolReturns) != 0 ||
		state.ExternalToolCancellation != nil || ok && active.DispatchAttempt != 0 {
		if state.PauseRequest != nil && *state.PauseRequest == req {
			return snapshot, nil
		}
		state.PauseRequest = &req
		encoded, err := encodeState(state)
		if err != nil {
			return kernel.Snapshot{}, err
		}
		return runner.applyPauseControl(ctx, snapshot, kernel.ControlPause, code, kernel.Mutation{
			Status: kernel.RunStatusRunning, State: encoded, Checkpoint: snapshot.Checkpoint,
			ErrorCode: snapshot.Run.ErrorCode, ErrorDetail: snapshot.Run.ErrorDetail,
			Events: []kernel.EventDraft{{Type: "agent.pause_requested", Message: reason}},
		}, EventRunPauseRequested)
	}
	m, err := state.userPauseMutation(snapshot, req)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	return runner.applyPauseControl(ctx, snapshot, kernel.ControlPause, code, m, EventRunPausedUser)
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

	var notes []SteeringRecord
	event := kernel.EventDraft{Type: "agent.user_resumed", Message: blockedCode}
	if note != "" {
		notes = []SteeringRecord{{ID: steeringID, Text: note, Source: "resume_note"}}
		state.AppliedSteeringCount++
		event.Data, err = json.Marshal(userResumedEventData{SteeringID: steeringID, SteeringNote: note})
		if err != nil {
			return kernel.Snapshot{}, err
		}
	}
	m, err := state.steeringMutation(snapshot, notes, event)
	if err != nil {
		return snapshot, err
	}
	return runner.applyPauseControl(ctx, snapshot, kernel.ControlResume, blockedCode, m, EventRunResumed)
}

func (r *Runner) pauseForUserRequest(ctx context.Context, s kernel.Snapshot, state runState) (kernel.Snapshot, bool, error) {
	if a := state.ToolAdmission; a != nil && a.Phase == toolAdmissionUnsent {
		state.requeueUnsentTool()
	}
	m, err := state.userPauseMutation(s, *state.PauseRequest)
	if err != nil {
		return s, true, err
	}
	next, err := r.commitNativeTransition(ctx, s, m)
	if err == nil {
		r.publishRunEvent(ctx, next, EventRunPausedUser, false)
	}
	return next, true, err
}

// pauseUnsentTool parks a pre-dispatch refused tool call (such as a disconnected
// browser transport) into RunStatusPausedUser without charging tool budget.
func (r *Runner) pauseUnsentTool(
	ctx context.Context, s kernel.Snapshot, state runState, call tools.Call, code, message string,
) (kernel.Snapshot, bool, error) {
	reason, err := jsoncontract.CanonicalUTF8Prefix(strings.TrimSpace(message), pauseReasonLimit)
	if err != nil {
		return s, true, err
	}
	if !validInputBinding(code) {
		code = PauseCodeBrowserDisconnected
	}

	req := PauseRequest{Code: code, Reason: reason}
	receiptOnly := false
	for range 8 {
		next, err := r.commitUnsentTool(ctx, s, state, call, &req, receiptOnly)
		if errors.Is(err, budget.ErrLedgerConflict) {
			continue
		}
		if err == nil {
			if next.Run.Status == kernel.RunStatusPausedUser {
				r.publishRunEvent(ctx, next, EventRunPausedUser, false)
			}
			return next, true, nil
		}
		if receiptOnly || (!errors.Is(err, kernel.ErrConflict) && !errors.Is(err, kernel.ErrExecutionConflict)) {
			return s, true, err
		}
		// A concurrent pause can revoke the lease. Only the same pending effect
		// may take the receipt-only path, with its original dispatch identity.
		latest, loadErr := r.runtime.Load(ctx, s.Run.ID)
		if loadErr != nil {
			return s, true, errors.Join(err, loadErr)
		}
		fresh, decodeErr := decodeState(latest.State)
		if decodeErr != nil || latest.Run.Status != kernel.RunStatusRunning || latest.Run.Frontier != s.Run.Frontier || fresh.ToolDispatchID != call.ID {
			return s, true, err
		}
		s, state, receiptOnly = latest, fresh, true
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
