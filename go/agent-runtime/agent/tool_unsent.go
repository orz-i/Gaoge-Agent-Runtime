package agent

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strconv"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/internal/featurecontrol"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

func originalToolReservation(q tools.ExecutionRequest) budget.Reservation {
	return budget.Reservation{ID: budget.ToolReservationID(q.RunID, q.Call.ID), RunID: q.RunID, RequestHash: kernel.Digest(q), Requested: budget.Usage{ToolCalls: 1}}
}

// The logical call and its usage reservation retain their identity. Only a
// proven no-send advances the physical attempt, whose retired ID stays closed.
func (state runState) toolEffectID(runID, callID string) string {
	id := budget.ToolReservationID(runID, callID)
	if attempt := state.ToolRequeues[callID]; attempt != 0 {
		return "tool_retry:" + kernel.Digest([2]string{id, strconv.FormatUint(attempt, 10)})
	}
	return id
}

// Plan the accounting change for the exact acknowledged native intent,
// never for a missing/foreign reservation or a successor's dispatch.
func (r *Runner) planUnsentTool(ctx context.Context, s kernel.Snapshot, state runState, call tools.Call) (*budget.LedgerMutation, error) {
	scope := s.Run.BudgetScopeID
	if scope == "" {
		if a := state.ToolAdmission; a != nil && a.LedgerID != "" {
			return nil, ErrToolReceiptMismatch
		}
		return nil, nil
	}
	a := state.ToolAdmission
	if r.boundedBudget == nil || state.ToolDispatchID != call.ID || !a.authorized(call) || !a.BudgetBound || a.LedgerID != scope {
		return nil, ErrToolReceiptMismatch
	}
	q := tools.ExecutionRequest{RunID: s.Run.ID, Call: call}
	l, _, err := r.boundedBudget.originalDispatchedTool(ctx, scope, q)
	if err != nil {
		return nil, err
	}
	expected := originalToolReservation(q)
	raw, err := json.Marshal(expected)
	if err != nil {
		return nil, err
	}
	proof := featurecontrol.Seal(q.RunID, l.Revision, "agent_tool_not_entered", scope, raw, nil)
	return budget.PlanUnsentToolDispatch(ctx, l, expected, proof)
}

func (r *Runner) commitUnsentTool(ctx context.Context, s kernel.Snapshot, state runState, call tools.Call, pause *PauseRequest, receiptOnly bool) (kernel.Snapshot, error) {
	q := tools.ExecutionRequest{RunID: s.Run.ID, Call: tools.CloneCall(call)}
	effect, err := r.loadOriginalToolEffect(ctx, s, state, q)
	if err != nil || s.Run.Frontier != effect.ID || effect.Phase != kernel.EffectPending {
		return s, errors.Join(ErrToolOutcomeUnknown, err)
	}
	plan, err := r.planUnsentTool(ctx, s, state, call)
	if err != nil {
		return s, err
	}
	state.ToolRequeues = maps.Clone(state.ToolRequeues)
	if err := state.markUnsentTool(call); err != nil {
		return s, err
	}
	closed := effect
	closed.Phase = kernel.EffectConsumed
	closed.Outcome = json.RawMessage(`{"disposition":"not_sent"}`)

	change := []kernel.EffectChange{{Before: &effect, After: closed}}
	if pause != nil && !receiptOnly && state.ToolDispatchID == "" && state.deferredToolCount() == 0 {
		state.requeueUnsentTool()
		m, err := state.userPauseMutation(s, *pause)
		if err != nil {
			return s, err
		}
		m.Ledger = plan
		m.Events = append([]kernel.EventDraft{{Type: "tool.admission_unsent", Message: call.ID}}, m.Events...)
		return r.applyOperationChanges(ctx, s, m, change, "", false)
	}
	if pause != nil {
		state.PauseRequest = pause
	}
	encoded, err := encodeState(state)
	if err != nil {
		return s, err
	}
	frontier := ""
	if state.ToolDispatchID != "" {
		frontier = state.toolEffectID(s.Run.ID, state.ToolDispatchID)
	}
	return r.applyOperationChanges(ctx, s, kernel.Mutation{
		Ledger: plan, Status: s.Run.Status, State: encoded, Checkpoint: s.Checkpoint,
		Events: []kernel.EventDraft{unsentToolEvent(call, r.clock.Now())},
	}, change, frontier, true)
}
func unsentToolEvent(call tools.Call, now time.Time) kernel.EventDraft {
	return kernel.EventDraft{Type: "tool.admission_unsent", Message: call.ID, Wakeup: true, WakeupAt: agentWakeupAt(now)}
}

func (state *runState) markUnsentTool(call tools.Call) error {
	if state.ToolDispatchID != call.ID || state.ToolRequeues[call.ID] == ^uint64(0) {
		return ErrToolOutcomeUnknown
	}
	if state.toolWait() != nil {
		return ErrToolOutcomeUnknown
	}
	current, ok := nextPendingCall(*state)
	if !ok || !sameRecoveredCall(current, call) {
		return ErrToolReceiptMismatch
	}
	if a := state.ToolAdmission; a != nil && !a.authorized(call) {
		return ErrToolReceiptMismatch
	}
	a := newToolAdmission(call, toolAdmissionAuthorized)
	if state.ToolAdmission != nil {
		copy := *state.ToolAdmission
		a = &copy
	}
	a.Phase = toolAdmissionUnsent
	state.ToolAdmission = a
	state.ToolDispatchID = ""
	if state.ToolRequeues == nil {
		state.ToolRequeues = make(map[string]uint64)
	}
	state.ToolRequeues[call.ID]++
	if state.deferredToolCount() != 0 {
		return state.activateDeferredChild()
	}
	return nil
}

func (state *runState) requeueUnsentTool() {
	ready := *state.ToolAdmission
	ready.Phase = toolAdmissionAuthorized
	state.ToolAdmission = &ready
}

// Consume a native no-send disposition, independently of the current Tool
// catalog, approval policy or local permit. Do not terminalize until any
// earlier physical siblings and staged receipts have drained.
func (r *Runner) finishUnsentTool(ctx context.Context, s kernel.Snapshot, state runState, call tools.Call) (kernel.Snapshot, error) {
	a := state.ToolAdmission
	if state.ToolDispatchID != "" || len(state.ToolReturns) != 0 || a == nil || !a.matches(call) || a.Phase != toolAdmissionUnsent {
		return s, ErrToolOutcomeUnknown
	}
	if s.Run.BudgetScopeID != a.LedgerID {
		return s, ErrToolReceiptMismatch
	}
	state.requeueUnsentTool()
	return r.commitToolTransition(ctx, s, state, s.Checkpoint, kernel.RunStatusRunning, kernel.EventDraft{Type: "tool.admission_requeued", Message: call.ID, Wakeup: true, WakeupAt: agentWakeupAt(r.clock.Now())})
}

// One no-send transition/closure path for capacity denial and interruption.
func (r *Runner) settleUnsentTool(ctx context.Context, s kernel.Snapshot, state runState, call tools.Call) (kernel.Snapshot, error) {
	next, err := r.commitUnsentTool(ctx, s, state, call, nil, true)
	if err != nil {
		return s, err
	}
	decoded, err := decodeState(next.State)
	if err != nil {
		return next, err
	}
	if decoded.ToolDispatchID != "" || decoded.deferredToolCount() != 0 {
		return next, nil
	}
	return r.finishUnsentTool(ctx, next, decoded, call)
}

// The caller owns the acknowledged intent and has not entered the executor.
// Caller cancellation cannot interrupt the bounded no-send commit.
func (r *Runner) parkOriginalUnsentTool(ctx context.Context, s kernel.Snapshot, state runState, call tools.Call, cause error) (kernel.Snapshot, bool, error) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	next, err := r.settleUnsentTool(cleanup, s, state, call)
	return next, true, errors.Join(cause, err)
}
