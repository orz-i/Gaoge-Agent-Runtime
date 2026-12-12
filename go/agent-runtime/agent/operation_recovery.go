package agent

import (
	"context"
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

// Cancel applies the original Run control. A local child that has stopped can
// supply its original Tool result without driving the parent Agent again.
func (r *Runner) Cancel(ctx context.Context, id string, revision uint64, reason string) (kernel.Snapshot, error) {
	if r == nil {
		return kernel.Snapshot{}, ErrInvalidRequest
	}
	stopped, err := r.runtime.Cancel(ctx, id, revision, reason)
	if !errors.Is(err, kernel.ErrEffectPending) || r.toolOutcomeVerifier == nil {
		return stopped, err
	}
	source, state, loadErr := r.loadState(ctx, id)
	if loadErr != nil {
		return source, errors.Join(err, loadErr)
	}
	if source.Run.Kind != RunKind || source.Run.Revision != revision {
		return source, kernel.ErrConflict
	}
	children, loadErr := r.runtime.ListChildRuns(ctx, id)
	if loadErr != nil {
		return source, errors.Join(err, loadErr)
	}
	for _, child := range children {
		if child.Run.Kind == RunKind && (child.Run.Status == kernel.RunStatusRunning || child.Run.Status == kernel.RunStatusWaitingInput || child.Run.Status == kernel.RunStatusPausedBudget || child.Run.Status == kernel.RunStatusPausedUser) {
			if _, stopErr := r.Cancel(ctx, child.Run.ID, child.Run.Revision, reason); stopErr != nil {
				return source, stopErr
			}
		}
	}
	for state.ToolDispatchID != "" || state.deferredToolCount() != 0 {
		if state.ToolDispatchID == "" {
			if activateErr := state.activateDeferredChild(); activateErr != nil {
				return source, errors.Join(err, activateErr)
			}
		}
		wait := state.toolWait()
		if wait == nil || wait.Kind != tools.PendingChildTerminal {
			return source, err
		}
		next, receiptErr := r.reconcileToolReceipt(ctx, source, state, wait.CallID)
		if receiptErr != nil {
			return next, errors.Join(err, receiptErr)
		}
		source = next
		state, loadErr = decodeState(next.State)
		if loadErr != nil {
			return source, loadErr
		}
	}
	return r.runtime.Cancel(ctx, id, source.Run.Revision, reason)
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
	original, err := r.loadOriginalToolEffect(ctx, s, state, q)
	if err != nil || original.Phase != kernel.EffectPending {
		return s, errors.Join(ErrToolOutcomeUnknown, err)
	}
	if r.toolOutcomeVerifier == nil {
		return s, ErrToolVerificationRequired
	}
	result, err := verifyCommittedTool(ctx, r.toolOutcomeVerifier, q)
	if err != nil {
		return s, err
	}
	if wait := state.toolWait(); wait != nil && wait.Kind == tools.PendingExternalResult && !validBindingFingerprint(result.Receipt.OwnerReceiptDigest) {
		return s, ErrToolReceiptMismatch
	}
	var ledger *budget.LedgerMutation
	if s.Run.BudgetScopeID != "" {
		if r.boundedBudget == nil {
			return s, ErrToolReceiptMismatch
		}
		ledger, err = r.boundedBudget.planToolReturn(ctx, s.Run.BudgetScopeID, q, true)
		if err != nil {
			return s, err
		}
	}
	out, err := r.recordOriginalToolReceipt(ctx, s, state, call, original, newToolOutcomeReceipt(result, nil), ledger)
	if err == nil && ledger != nil {
		err = r.boundedBudget.ports.Project(ctx, ledger.Next())
	}
	return out, err
}

func (r *Runner) loadOriginalToolEffect(ctx context.Context, s kernel.Snapshot, state runState, request tools.ExecutionRequest) (kernel.Effect, error) {
	effect, err := r.runtime.LoadEffect(ctx, state.toolEffectID(s.Run.ID, request.Call.ID))
	if err != nil {
		return effect, err
	}
	original, err := decodeToolEffectRequest(effect.Input)
	if err != nil || effect.RunID != s.Run.ID || effect.Kind != "tool" || !reflect.DeepEqual(original, request) {
		return kernel.Effect{}, ErrToolReceiptMismatch
	}
	return effect, nil
}
