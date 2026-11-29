package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

// ExternalToolControl identifies the original pending physical call and the
// already elected host cancellation. ParentRunID is the immediate frozen
// Harness delegation parent. Deferred members have independent native Runs.
type ExternalToolControl struct {
	Actor       kernel.ActorRef `json:"actor"`
	ParentRunID string          `json:"parentRunID,omitempty"`
	RunID       string          `json:"runID"`
	CallID      string          `json:"callID"`
	OperationID string          `json:"operationID"`
	InputDigest string          `json:"inputDigest"`
	ControlID   string          `json:"controlID"`
}

// ExternalToolNoEffectReceipt is the owner's durable proof that its
// original operation was withdrawn before starting.
type ExternalToolNoEffectReceipt struct {
	ExternalToolControl
	ReceiptID string `json:"receiptID"`
}

// ExternalToolNoEffectVerifier is installed at composition. It only reads
// the original owner's elected cancellation and its stored no-effect receipt.
// It must never cancel, launch, retry or infer a receipt from missing data.
type ExternalToolNoEffectVerifier interface {
	VerifyExternalToolNoEffect(context.Context, tools.ExecutionRequest, ExternalToolControl) (ExternalToolNoEffectReceipt, error)
}

type externalToolCancellation struct {
	EffectID       string `json:"effectID"`
	SourceRevision uint64 `json:"sourceRevision"`
}

func controlIdentity(value string) bool {
	return value != "" && len(value) <= 128 && strings.TrimSpace(value) == value
}

type originalExternalControlWait struct {
	snapshot kernel.Snapshot
	state    runState
	effect   kernel.Effect
	request  tools.ExecutionRequest
	receipt  *ExternalToolNoEffectReceipt
}

// VerifyExternalToolControlWait checks the original native Tool Effect. The
// external owner separately validates its operation and withdrawal.
func (r *Runner) VerifyExternalToolControlWait(ctx context.Context, revision uint64, control ExternalToolControl) error {
	_, err := r.externalControlWait(ctx, revision, control)
	return err
}

func (r *Runner) externalControlWait(ctx context.Context, revision uint64, c ExternalToolControl) (originalExternalControlWait, error) {
	var out originalExternalControlWait
	if r == nil || ctx == nil || revision == 0 || !controlIdentity(c.ControlID) || c.Actor.TenantID == "" || c.Actor.ActorID == "" {
		return out, ErrInvalidRequest
	}
	if r.externalNoEffectVerifier == nil {
		return out, ErrToolVerificationRequired
	}
	s, state, err := r.loadState(ctx, c.RunID)
	if err != nil {
		return out, err
	}
	out.snapshot, out.state = s, state
	if s.Run.Kind != RunKind || s.Run.Actor != c.Actor || s.Run.ParentRunID != "" || s.Run.LogicalParentRunID != c.ParentRunID {
		return out, ErrToolReceiptMismatch
	}
	if previous := state.ExternalToolCancellation; previous != nil {
		if s.Run.Status != kernel.RunStatusRunning || previous.SourceRevision == 0 || previous.SourceRevision >= s.Run.Revision {
			return out, ErrToolReceiptMismatch
		}
		if revision != s.Run.Revision && revision != previous.SourceRevision {
			return out, kernel.ErrConflict
		}
		effect, err := r.runtime.LoadEffect(ctx, previous.EffectID)
		if err != nil {
			return out, err
		}
		out.request, err = decodeToolEffectRequest(effect.Input)
		var receipt ExternalToolNoEffectReceipt
		if err != nil || effect.RunID != c.RunID || effect.Kind != "tool" || effect.Phase != kernel.EffectConsumed ||
			out.request.RunID != c.RunID || out.request.Call.ID != c.CallID ||
			json.Unmarshal(effect.Outcome, &receipt) != nil || receipt.ExternalToolControl != c || !controlIdentity(receipt.ReceiptID) {
			return out, ErrToolReceiptMismatch
		}
		out.receipt = &receipt
		return out, nil
	}
	if s.Run.Revision != revision {
		return out, kernel.ErrConflict
	}
	call, waiting, err := FrozenExternalToolCall(s)
	if err != nil || !waiting || state.deferredToolCount() != 0 {
		return out, errors.Join(ErrToolOutcomeUnknown, err)
	}
	wait := state.toolWait()
	if wait.SignalID != "" || call.ID != c.CallID || wait.OperationID != c.OperationID || wait.InputDigest != c.InputDigest {
		return out, ErrToolReceiptMismatch
	}
	out.request = tools.ExecutionRequest{RunID: c.RunID, Call: tools.CloneCall(call)}
	effect, err := r.loadOriginalToolEffect(ctx, s, state, out.request)
	if err != nil || effect.Phase != kernel.EffectPending {
		return out, errors.Join(ErrToolOutcomeUnknown, err)
	}
	out.effect = effect
	return out, nil
}

// ReconcileExternalToolNoEffectForControl records only the original no-effect
// receipt. The native Run stays fenced against Resume until the elected control
// cancels it. A retry after a lost response uses the same durable receipt.
func (r *Runner) ReconcileExternalToolNoEffectForControl(ctx context.Context, revision uint64, control ExternalToolControl) (kernel.Snapshot, error) {
	original, err := r.externalControlWait(ctx, revision, control)
	if err != nil {
		return original.snapshot, err
	}
	receipt, err := r.externalNoEffectVerifier.VerifyExternalToolNoEffect(ctx, tools.ExecutionRequest{RunID: control.RunID, Call: tools.CloneCall(original.request.Call)}, control)
	if err != nil {
		return original.snapshot, errors.Join(ErrToolOutcomeUnknown, err)
	}
	if receipt.ExternalToolControl != control || !controlIdentity(receipt.ReceiptID) {
		return original.snapshot, ErrToolReceiptMismatch
	}
	if original.receipt != nil {
		if *original.receipt != receipt {
			return original.snapshot, ErrToolReceiptMismatch
		}
		return original.snapshot, nil
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return original.snapshot, err
	}
	var ledger *budget.LedgerMutation
	if scope := original.snapshot.Run.BudgetScopeID; scope != "" {
		if r.boundedBudget == nil {
			return original.snapshot, ErrToolReceiptMismatch
		}
		l, res, err := r.boundedBudget.originalDispatchedTool(ctx, scope, original.request)
		if err != nil {
			return original.snapshot, errors.Join(ErrToolOutcomeUnknown, err)
		}
		ledger, err = budget.PlanLedgerMutation(ctx, l, func(c budget.Coordinator) error {
			_, err := c.Settle(ctx, scope, res.ID, budget.Usage{}, nil)
			return err
		})
		if err != nil {
			return original.snapshot, errors.Join(ErrToolOutcomeUnknown, err)
		}
	}
	state := original.state
	state.clearToolDispatch(original.request.Call.ID)
	state.removeToolReturn(original.request.Call.ID)
	state.PendingCalls = remainingPendingCalls(state)
	delete(state.ToolRequeues, original.request.Call.ID)
	state.ExternalToolCancellation = &externalToolCancellation{EffectID: original.effect.ID, SourceRevision: revision}
	s, effect := original.snapshot, original.effect
	encoded, err := encodeState(state)
	if err != nil {
		return s, err
	}
	m := kernel.Mutation{Ledger: ledger, Status: s.Run.Status, State: encoded, Checkpoint: s.Checkpoint, ErrorCode: s.Run.ErrorCode, ErrorDetail: s.Run.ErrorDetail}
	if ledger != nil {
		m.Events = []kernel.EventDraft{{Type: "tool.external_no_effect", Message: control.CallID}}
	}

	next := effect
	next.Phase = kernel.EffectConsumed
	next.Outcome = raw
	changes := []kernel.EffectChange{{Before: &effect, After: next}}
	frontier := s.Run.Frontier
	if frontier == effect.ID {
		frontier = ""
	}
	result, err := r.applyOperationChanges(ctx, s, m, changes, frontier, true)
	if err != nil {
		return s, err
	}
	if ledger != nil {
		err = r.boundedBudget.ports.Project(ctx, ledger.Next())
	}
	return result, err
}
