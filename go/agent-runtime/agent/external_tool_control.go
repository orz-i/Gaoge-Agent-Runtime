package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/internal/featurecontrol"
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
	Receipt        ExternalToolNoEffectReceipt `json:"receipt"`
	Call           tools.Call                  `json:"call"`
	EffectID       string                      `json:"effectID"`
	SourceRevision uint64                      `json:"sourceRevision"`
	SourceHash     string                      `json:"sourceHash"`
}

func controlIdentity(value string) bool {
	return value != "" && len(value) <= 128 && strings.TrimSpace(value) == value
}

type originalExternalControlWait struct {
	snapshot   kernel.Snapshot
	state      runState
	effect     kernel.Effect
	request    tools.ExecutionRequest
	returnHash string
}

// VerifyExternalToolControlWait checks native callback return before the owner
// elects a no-effect receipt. The owner independently checks its own election.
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
	if s.Run.Kind != RunKind || s.Run.Actor != c.Actor || s.Run.ParentRunID != "" {
		return out, ErrToolReceiptMismatch
	}
	if previous := state.ExternalToolCancellation; previous != nil {
		if previous.Receipt.ExternalToolControl != c {
			return out, ErrToolReceiptMismatch
		}
		out.request = tools.ExecutionRequest{RunID: c.RunID, Call: tools.CloneCall(previous.Call)}
		if previous.Call.ID != c.CallID || !previous.validSource(s) {
			return out, ErrToolReceiptMismatch
		}
		if revision != s.Run.Revision && revision != previous.SourceRevision {
			return out, kernel.ErrConflict
		}
		return out, r.verifyRecordedControl(ctx, s, previous)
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
	effect, err := r.runtime.LoadEffect(ctx, "tool:"+c.RunID+":"+c.CallID)
	if err != nil || effect.Phase != kernel.EffectPending || effect.RunID != c.RunID || effect.Kind != "tool" {
		return out, errors.Join(ErrToolOutcomeUnknown, err)
	}
	var original tools.ExecutionRequest
	if json.Unmarshal(effect.Input, &original) != nil || kernel.Digest(original) != kernel.Digest(out.request) {
		return out, ErrToolReceiptMismatch
	}
	out.effect = effect
	out.returnHash = kernel.Digest(effect.Input)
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
	if previous := original.state.ExternalToolCancellation; previous != nil {
		if previous.Receipt != receipt {
			return original.snapshot, ErrToolReceiptMismatch
		}
		return original.snapshot, nil
	}
	state := original.state
	var ledger *budget.LedgerMutation
	if scope := original.snapshot.Run.BudgetScopeID; scope != "" {
		raw, marshalErr := json.Marshal(receipt)
		if marshalErr != nil {
			return original.snapshot, marshalErr
		}
		if ledger, err = r.planVerifiedToolSettlement(ctx, original.request, scope, budget.Usage{}, raw); err != nil {
			return original.snapshot, errors.Join(ErrToolOutcomeUnknown, err)
		}
	}
	state.clearToolDispatch(original.request.Call.ID)
	state.removeToolReturn(original.request.Call.ID)
	state.PendingCalls = remainingPendingCalls(state)
	state.ExternalToolCancellation = &externalToolCancellation{Receipt: receipt, Call: tools.CloneCall(original.request.Call), EffectID: original.effect.ID, SourceRevision: revision, SourceHash: original.returnHash}
	next, err := r.applyExternalControlState(ctx, original.snapshot, original.effect, state, ledger)
	if err != nil {
		return original.snapshot, err
	}
	if ledger != nil {
		if e := r.boundedBudget.ports.Project(ctx, ledger.Next()); e != nil {
			return next, e
		}
	}
	return next, nil
}

func (r *Runner) applyExternalControlState(ctx context.Context, s kernel.Snapshot, effect kernel.Effect, state runState, ledger *budget.LedgerMutation) (kernel.Snapshot, error) {
	encoded, err := encodeState(state)
	if err != nil {
		return s, err
	}
	m := kernel.Mutation{Ledger: ledger, Status: s.Run.Status, State: encoded, Checkpoint: s.Checkpoint, ErrorCode: s.Run.ErrorCode, ErrorDetail: s.Run.ErrorDetail}
	if ledger != nil {
		m.Events = []kernel.EventDraft{{Type: "tool.external_no_effect", Message: state.ExternalToolCancellation.Call.ID}}
	}

	raw, err := json.Marshal(state.ExternalToolCancellation.Receipt)
	if err != nil {
		return s, err
	}
	next := effect
	next.Phase = kernel.EffectConsumed
	next.Outcome = raw
	changes := []kernel.EffectChange{{Before: &effect, After: next}}
	frontier := s.Run.Frontier
	if frontier == effect.ID {
		frontier = ""
	}
	proof := featurecontrol.Seal(s.Run.ID, s.Run.Revision, "agent_effect_transition", kernel.Digest(s), m.State, kernel.EffectTransitionTarget(m, changes, frontier))
	return r.runtime.ApplyEffects(ctx, s, m, changes, frontier, proof, true)
}

func (r *Runner) verifyRecordedControl(ctx context.Context, s kernel.Snapshot, p *externalToolCancellation) error {
	e, err := r.runtime.LoadEffect(ctx, p.EffectID)
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(p.Receipt)
	if e.RunID != s.Run.ID || e.Phase != kernel.EffectConsumed || kernel.Digest(e.Outcome) != kernel.Digest(raw) || kernel.Digest(e.Input) != p.SourceHash {
		return ErrToolReceiptMismatch
	}
	return nil
}

func (proof *externalToolCancellation) validSource(s kernel.Snapshot) bool {
	return proof.SourceRevision != 0 && proof.SourceRevision < s.Run.Revision &&
		proof.EffectID != "" && len(proof.SourceHash) == 64 && s.Run.Status == kernel.RunStatusRunning
}
