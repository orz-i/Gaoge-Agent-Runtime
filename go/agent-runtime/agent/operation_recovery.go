package agent

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

// ReconcileToolOutcome records the original external evidence under the native
// operation identity. It cannot execute a Tool or infer a return from lease TTL.
func (r *Runner) ReconcileToolOutcome(ctx context.Context, id string, rev uint64, callID string) (kernel.Snapshot, error) {
	s, state, err := r.loadState(ctx, id)
	if err != nil {
		return s, err
	}
	if rev != s.Run.Revision {
		return s, kernel.ErrConflict
	}
	return r.reconcileToolReceipt(ctx, s, state, callID)
}

func (r *Runner) ReconcileExternalToolForControl(ctx context.Context, id string, rev uint64, callID string) (kernel.Snapshot, error) {
	return r.ReconcileToolOutcome(ctx, id, rev, callID)
}

func (r *Runner) reconcileOriginalToolReturnIfPresent(ctx context.Context, s kernel.Snapshot, state runState) (kernel.Snapshot, bool, error) {
	if state.ToolDispatchID == "" {
		return s, false, nil
	}
	out, err := r.reconcileToolReceipt(ctx, s, state, state.ToolDispatchID)
	return out, true, err
}

func (r *Runner) reconcileToolReceipt(ctx context.Context, s kernel.Snapshot, state runState, callID string) (kernel.Snapshot, error) {
	if s.Run.Status != kernel.RunStatusRunning {
		return s, ErrToolOutcomeUnknown
	}
	if state.ToolDispatchID == "" && state.deferredToolCount() > 0 {
		if e := state.activateDeferredChild(); e != nil {
			return s, e
		}
	}
	call, ok := nextPendingCall(state)
	if !ok || state.ToolDispatchID != callID || call.ID != callID {
		return s, ErrToolReceiptMismatch
	}
	q := tools.ExecutionRequest{RunID: s.Run.ID, Call: tools.CloneCall(call)}
	e, err := r.runtime.LoadEffect(ctx, state.toolEffectID(s.Run.ID, callID))
	if err != nil || e.RunID != s.Run.ID || e.Kind != "tool" {
		return s, errors.Join(ErrToolOutcomeUnknown, err)
	}
	var original tools.ExecutionRequest
	if json.Unmarshal(e.Input, &original) != nil || !reflect.DeepEqual(original, q) {
		return s, ErrToolReceiptMismatch
	}
	var outcome toolOutcomeReceipt
	var ledger *budget.LedgerMutation
	if e.Phase == kernel.EffectRecorded {
		if json.Unmarshal(e.Outcome, &outcome) != nil {
			return s, ErrToolReceiptMismatch
		}
	} else if e.Phase == kernel.EffectPending {
		settled := false
		if s.Run.BudgetScopeID != "" {
			if r.boundedBudget == nil {
				return s, ErrToolReceiptMismatch
			}
			l, loadErr := r.boundedBudget.bindReceiptScope(ctx, s.Run.ID, s.Run.BudgetScopeID)
			if loadErr != nil {
				return s, loadErr
			}
			res := l.Reservations[originalToolReservation(q).ID]
			if res.Status == budget.ReservationSettled {
				outcome, err = decodeToolOutcome(res.Receipt, callID)
				if err != nil {
					return s, err
				}
				settled = true
			}
		}
		if !settled {
			if r.toolOutcomeVerifier == nil {
				return s, ErrToolVerificationRequired
			}
			result, verifyErr := verifyCommittedTool(ctx, r.toolOutcomeVerifier, q)
			if verifyErr != nil {
				return s, verifyErr
			}
			if state.toolWait() != nil && state.toolWait().Kind == tools.PendingExternalResult && !validBindingFingerprint(result.Receipt.OwnerReceiptDigest) {
				return s, ErrToolReceiptMismatch
			}
			outcome = newToolOutcomeReceipt(result, nil)
			if s.Run.BudgetScopeID != "" {
				ledger, err = r.boundedBudget.planToolReturn(ctx, s.Run.BudgetScopeID, q, result, nil, true)
				if err != nil {
					return s, err
				}
			}
		}
	} else {
		return s, ErrToolOutcomeUnknown
	}
	if _, err = outcome.terminalError(callID); err != nil {
		return s, err
	}
	approval := durableApprovalSource(s, state, call)
	if err = state.stageToolReceipt(call, outcome, approval); err != nil {
		return s, err
	}
	encoded, err := encodeState(state)
	if err != nil {
		return s, err
	}
	out, err := r.commitOperationTransition(ctx, s, kernel.Mutation{Ledger: ledger, Status: s.Run.Status, State: encoded, Checkpoint: s.Checkpoint, Events: []kernel.EventDraft{{Type: "tool.receipt_recovered", Message: callID, Wakeup: true}}}, true)
	if err == nil && ledger != nil {
		err = r.boundedBudget.ports.Project(ctx, ledger.Next())
	}
	return out, err
}
