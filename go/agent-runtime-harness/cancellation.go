package harness

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/handoff"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/runrelation"
)

// ErrHandoffCancellationUnverified means a delegated ChildRunner owns a Run
// that the Harness-local Kernel cannot observe or cancel. No terminal status
// may be projected without a verified, route-owned cancellation outcome.
var ErrHandoffCancellationUnverified = errors.New("harness handoff child cancellation is unverified")

// ErrRuntimeCancellationUnverified means the original execution owner or
// physical outcome could not be verified. It never certifies no effect.
var ErrRuntimeCancellationUnverified = errors.New("harness runtime cancellation outcome is unverified")

var ErrCancellationOutcomeUnknown = fmt.Errorf("original cancellation outcome is unknown: %w", ErrConflict)

// cancelSelectedRun binds one authorized product command to its original Run.
func (runner *Runner) cancelSelectedRun(ctx context.Context, turn Turn, owner Invocation, reason string) (kernel.Snapshot, error) {
	var cause error
	for range maxRuntimeSyncRetryAttempts {
		current, err := runner.runtime.Load(ctx, owner.ExecutionRefID)
		if errors.Is(err, kernel.ErrNotFound) && isHandoffDelegationInvocation(owner) {
			_, _, selection, _, err := runner.nativeChildSelection(ctx, turn, owner, kernel.RunStatusCancelled, reason)
			if err != nil {
				return current, err
			}
			decision, err := runner.decideNativeCreation(ctx, selection)
			if errors.Is(err, kernel.ErrAlreadyExists) {
				continue
			}
			if err != nil {
				return current, errors.Join(ErrCancellationOutcomeUnknown, err)
			}
			_, err = runner.projectUncreatedNativeChild(ctx, turn, owner, decision)
			return current, err
		}
		if err != nil {
			return current, errors.Join(cause, err)
		}
		if owner.ParentItemID == "" {
			if err = validateRootRuntimeOwnership(owner, current); err != nil {
				return current, err
			}
		} else {
			if !isHandoffDelegationInvocation(owner) {
				return current, ErrHandoffCancellationUnverified
			}
			if current.Run.Kind == handoff.RemoteAgentRunKind {
				return runner.cancelRemoteChild(ctx, owner, current)
			}
			if current.Run.Status == kernel.RunStatusCompleted || current.Run.Status == kernel.RunStatusFailed {
				err = runner.verifyNativeChild(ctx, owner, current)
			} else {
				_, err = runner.verifyNativeStop(ctx, owner, current)
			}
			if err != nil {
				return current, err
			}
		}
		if terminalRuntimeStatus(current.Run.Status) {
			return current, nil
		}
		if err = runner.cancelRemoteChildren(ctx, turn.ID, current.Run.ID); err != nil {
			return current, err
		}
		cancelled, err := runner.agent.Cancel(ctx, current.Run.ID, current.Run.Revision, reason)
		if err == nil {
			return cancelled, nil
		}
		if !errors.Is(err, kernel.ErrConflict) && !errors.Is(err, kernel.ErrTerminal) {
			// A lost local ACK can be observed from the same original Run.
			observed, readErr := runner.runtime.Load(ctx, current.Run.ID)
			if readErr == nil && terminalRuntimeStatus(observed.Run.Status) {
				return observed, nil
			}
			return current, errors.Join(ErrCancellationOutcomeUnknown, err, readErr)
		}
		cause = err
	}
	return kernel.Snapshot{}, errors.Join(ErrConflict, cause)
}

// Native Store edges define the local subtree. Only external protocol
// commands need the original adapter selected by the Host.
func (runner *Runner) cancelRemoteChildren(ctx context.Context, turnID, runID string) error {
	children, err := runner.runtime.ListChildRuns(ctx, runID)
	if err != nil {
		return err
	}
	for _, child := range children {
		if child.Run.Kind == handoff.RemoteAgentRunKind {
			owner, err := runner.store.GetInvocationByExecutionRefID(ctx, child.Run.ID)
			if errors.Is(err, ErrNotFound) && runner.externalTerminalChild != nil && terminalRuntimeStatus(child.Run.Status) && child.Run.LogicalParentRunID == runID {
				parent, e := runner.runtime.Load(ctx, runID)
				if e == nil && runner.externalTerminalChild(parent.Run, child) {
					continue
				}
			}
			if err != nil || owner.TurnID != turnID {
				return errors.Join(ErrHandoffCancellationUnverified, err)
			}
			if _, err = runner.cancelRemoteChild(ctx, owner, child); err != nil {
				return err
			}
		} else if !terminalRuntimeStatus(child.Run.Status) {
			if err = runner.cancelRemoteChildren(ctx, turnID, child.Run.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (runner *Runner) cancelRemoteChild(ctx context.Context, owner Invocation, current kernel.Snapshot) (kernel.Snapshot, error) {
	adapter := runner.standardRemoteCoordinator()
	d, parent, err := runner.localHandoffCancellationAuthority(ctx, owner, current)
	if err != nil || adapter == nil || !d.Remote || !adapter.ObservesRemoteShadow(ctx, runner.runtime, d, current) {
		return current, errors.Join(ErrHandoffCancellationUnverified, err)
	}
	if terminalRuntimeStatus(current.Run.Status) {
		return current, nil
	}
	_, err = adapter.CancelRemoteDelegation(ctx, runner.runtime, d, parent, current)
	result, loadErr := runner.runtime.Load(ctx, current.Run.ID)
	if loadErr != nil || !terminalRuntimeStatus(result.Run.Status) ||
		!handoff.VerifiedChildRun(d, parent, result) || !adapter.ObservesRemoteShadow(ctx, runner.runtime, d, result) {
		return current, errors.Join(ErrCancellationOutcomeUnknown, err, loadErr)
	}
	return result, nil
}

// localHandoffCancellationAuthority proves that a coincidentally present
// Kernel Run belongs to the exact routed child before any local Cancel or
// terminal projection. The immutable Delegation Item names its original
// parent Run, and the child's hashed input supplies its frozen task envelope.
// Missing/corrupt evidence is unknown remote outcome, never local authority.
func (runner *Runner) originalHandoffParent(ctx context.Context, child Invocation) (handoff.Delegation, Invocation, error) {
	return readOriginalHandoffParent(ctx, runner.store, runner.relationReader, child)
}

// The native budget binding, negative decision and ordinary child control
// share this exact original Host selection. Only a legacy fixed opaque
// route may lack the complete execution envelope.
func readOriginalHandoffParent(ctx context.Context, store Store, relations ContextRunRelationSource, child Invocation) (handoff.Delegation, Invocation, error) {
	unverified := func(e error) (handoff.Delegation, Invocation, error) {
		return handoff.Delegation{}, Invocation{}, errors.Join(ErrHandoffCancellationUnverified, e)
	}
	binding, err := frozenChildRoot(child)
	if err != nil {
		return unverified(err)
	}
	d, err := decodeFrozenHandoffDelegation(child.Input)
	if err != nil {
		return unverified(err)
	}
	item, err := store.GetItem(ctx, child.ParentItemID)
	if err != nil {
		return unverified(err)
	}
	if item.ID != child.ParentItemID || item.TurnID != child.TurnID || item.Seq == 0 ||
		item.Kind != ItemDelegation || item.Status != ItemStarted || item.RunID != child.ExecutionRefID || item.InvocationID == "" {
		return unverified(ErrConflict)
	}
	var payload delegationItemPayload
	if !decodeTypedAuthorityJSON(item.Payload, &payload) || !matchesDelegationPayload(payload, d, payload.ParentRunID) ||
		d.ChildRunID != child.ExecutionRefID || strings.TrimSpace(payload.ParentRunID) == "" {
		return unverified(ErrConflict)
	}
	parent, err := store.GetInvocation(ctx, item.InvocationID)
	if err != nil || parent.ID != item.InvocationID || parent.ID == child.ID || parent.TurnID != child.TurnID || parent.ExecutionRefID != payload.ParentRunID {
		return unverified(errors.Join(ErrConflict, err))
	}
	if payload.Execution == nil || relations == nil {
		return unverified(ErrConflict)
	}
	if _, valid := frozenDelegationAdmissionPayload(child, item); !valid || invocationAttempt(parent) != binding.immediateParent() {
		return unverified(ErrConflict)
	}
	if _, err = verifyProtectiveInvocation(ctx, store, child); err != nil {
		return unverified(err)
	}
	root, err := loadTopLevelInvocation(ctx, store, child.TurnID)
	if err != nil {
		return unverified(err)
	}
	if _, err = verifyFrozenChildAttempts(ctx, store, child, root); err != nil {
		return unverified(err)
	}
	edge, err := relations.GetByChild(ctx, child.ExecutionRefID)
	if err != nil || edge.Kind != runrelation.KindDelegation || edge.ParentRunID != parent.ExecutionRefID || edge.ChildRunID != child.ExecutionRefID || edge.OwnerNodeID != d.ID {
		return unverified(errors.Join(ErrConflict, err))
	}
	return d, parent, nil
}

func (runner *Runner) handoffParentRun(ctx context.Context, child Invocation) (handoff.Delegation, kernel.Run, error) {
	d, parent, err := runner.originalHandoffParent(ctx, child)
	if err != nil {
		return handoff.Delegation{}, kernel.Run{}, err
	}
	source, err := runner.runtime.Load(ctx, parent.ExecutionRefID)
	if err != nil {
		return handoff.Delegation{}, kernel.Run{}, errors.Join(ErrHandoffCancellationUnverified, err)
	}
	return d, source.Run, nil
}

// A stop uses the original route, relation, sealed input and physical owner.
// It never grants a continuation or projects a successful model result.
func (runner *Runner) verifyNativeStop(ctx context.Context, child Invocation, candidate kernel.Snapshot) (handoff.Delegation, error) {
	d, parent, err := runner.handoffParentRun(ctx, child)
	if err != nil || runner.nativeLocalDelegation(d) == nil || !handoff.VerifiedNativeCancellation(d, parent, candidate, child.Input) {
		return handoff.Delegation{}, errors.Join(ErrRuntimeCancellationUnverified, ErrHandoffCancellationUnverified, err)
	}
	return d, nil
}

func (runner *Runner) localHandoffCancellationAuthority(ctx context.Context, child Invocation, candidate kernel.Snapshot) (handoff.Delegation, kernel.Run, error) {
	d, parent, err := runner.handoffParentRun(ctx, child)
	if err != nil || !handoff.VerifiedChildRun(d, parent, candidate) ||
		(d.NativeLocal && !agent.MatchesFrozenOrigin(candidate, child.Input)) {
		return handoff.Delegation{}, kernel.Run{}, errors.Join(ErrHandoffCancellationUnverified, err)
	}
	return d, parent, nil
}

// Host controls use the same original child selection as projection. The
// Store checks native ancestor liveness in the control transaction.
func (runner *Runner) verifyNativeChild(ctx context.Context, owner Invocation, candidate kernel.Snapshot) error {
	frozen, _, err := runner.localHandoffCancellationAuthority(ctx, owner, candidate)
	if err != nil || !frozen.NativeLocal || runner.nativeLocalDelegation(frozen) == nil {
		return errors.Join(ErrRuntimeCancellationUnverified, err)
	}
	return nil
}
