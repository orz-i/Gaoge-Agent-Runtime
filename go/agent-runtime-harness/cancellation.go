package harness

import (
	"context"
	"encoding/json"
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

func (runner *Runner) cancelRuntimeRun(
	ctx context.Context, turn Turn,
	runID string,
	reason string,
	root *Invocation,
) (kernel.Snapshot, bool, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return kernel.Snapshot{}, false, ErrInvalidRequest
	}
	var delegatedChild *Invocation
	if runner.store != nil {
		owner, ownerErr := runner.store.GetInvocationByExecutionRefID(ctx, runID)
		if ownerErr != nil && !errors.Is(ownerErr, ErrNotFound) {
			return kernel.Snapshot{}, false, ownerErr
		}
		if ownerErr == nil && isHandoffDelegationInvocation(owner) {
			delegatedChild = &owner
		}
	}
	nativeSelected := false
	if delegatedChild != nil {
		d, e := decodeFrozenHandoffDelegation(delegatedChild.Input)
		if e != nil {
			return kernel.Snapshot{}, false, ErrHandoffCancellationUnverified
		}
		nativeSelected = d.NativeLocal
		if delegatedChild.TurnID != turn.ID {
			return kernel.Snapshot{}, false, ErrHandoffCancellationUnverified
		}
		intent, bound := ctx.Value(cancellationElectionKey{}).(Item)
		if !nativeSelected && !d.Remote {
			if !bound || intent.TurnID != turn.ID || !ValidCancellationFenceIntentAdmission(intent) || intent.Seq == 0 {
				return kernel.Snapshot{}, false, ErrHandoffCancellationUnverified
			}
		} else if _, e = runner.bindCancellationAttempt(ctx, turn, runID, *delegatedChild); e != nil {
			return kernel.Snapshot{}, false, e
		}
	}
	if delegatedChild != nil && !nativeSelected {
		// Run IDs, Actor/Thread and even full frozen Goal/RequestID prove
		// task identity but not which Kernel/ChildRunner owns its effect.
		// A remote Run may have an exact metadata twin in this Kernel.
		// Reuse the existing immutable grant ledger first: an undisbursed
		// Handoff is safe to mark cancelled without touching any local Run.
		possible, proofErr := runner.handoffPhysicalEffectPossible(ctx, *delegatedChild)
		if proofErr != nil {
			return kernel.Snapshot{}, false, proofErr
		}
		if !possible {
			if intent, _ := ctx.Value(cancellationElectionKey{}).(Item); intent.ID == "" {
				// An absent Host claim is not a no-dispatch certificate for
				// a protocol which already created its native intent.
				if _, e := runner.runtime.Load(ctx, runID); e == nil {
					possible = true
				} else if !errors.Is(e, kernel.ErrNotFound) {
					return kernel.Snapshot{}, false, e
				}
			}
		}
		if !possible {
			return kernel.Snapshot{}, false, runner.projectUndispatchedHandoffCancellation(ctx, *delegatedChild, reason)
		}
		// A delegated child must use a verified original, statically
		// composed local Agent or authenticated remote A2A Shadow route.
		// No generic dynamic ChildRunner can inherit physical control.
		if _, ok := runner.handoffs.(*handoff.Coordinator); !ok {
			return kernel.Snapshot{}, false, fmt.Errorf("unproven Handoff route %q: %w", runID, ErrHandoffCancellationUnverified)
		}
	}
	var lastNativeNoEffect error
	for range maxRuntimeSyncRetryAttempts {
		current, err := runner.runtime.Load(ctx, runID)
		if errors.Is(err, kernel.ErrNotFound) {
			if nativeSelected {
				turn, e := loadVerifiedTurnIdentity(ctx, runner.store, delegatedChild.TurnID)
				if e != nil {
					return kernel.Snapshot{}, false, e
				}
				_, _, q, _, e := runner.nativeChildSelection(ctx, turn, *delegatedChild, kernel.RunStatusCancelled, reason)
				if e != nil {
					return kernel.Snapshot{}, false, e
				}
				d, e := runner.decideNativeCreation(ctx, q)
				if errors.Is(e, kernel.ErrAlreadyExists) {
					continue
				}
				if e != nil {
					return kernel.Snapshot{}, false, errors.Join(ErrExecutionOutcomeUnknown, e)
				}
				_, e = runner.projectUncreatedNativeChild(ctx, turn, *delegatedChild, d)
				return kernel.Snapshot{}, false, e
			}
			if delegatedChild != nil && !terminalInvocationStatus(delegatedChild.Status) {
				return kernel.Snapshot{}, false, ErrHandoffCancellationUnverified // original opaque dispatch remains unresolved
			}
			return kernel.Snapshot{}, false, runner.verifyMissingRelatedCancellation(ctx, turn, runID, reason)
		}
		if err != nil {
			// The read precedes native/protocol control. It says nothing
			// about the outcome of an earlier admitted operation.
			return kernel.Snapshot{}, false, cancellationReadNoEffect{cause: err}
		}
		// Root cancellation is also physical execution authority. Verify the
		// original frozen root before any native control or
		// acceptance of a coincidentally terminal same-ID Run. This direct
		// pre-effect proof permits safe cancellation-intent retirement.
		if root != nil {
			// Only the original root Turn's caller can supply root authority.
			// A foreign same-ID Invocation from a DIFFERENT Turn cannot lend
			// its identity to a remotely owned RunRelation descendant.
			if root.ParentItemID != "" || root.ExecutionRefID != runID {
				return kernel.Snapshot{}, true, cancellationReadNoEffect{cause: ErrConflict}
			}
			if err := validateRootRuntimeOwnership(*root, current); err != nil {
				return kernel.Snapshot{}, true, cancellationReadNoEffect{cause: err}
			}
		}
		// The same route and immutable parent proof gates observation and
		// control; a matching same-ID Run cannot substitute an owner.
		delegation, parentRun, err := runner.verifiedLocalRelation(ctx, current, true)
		if err != nil {
			if delegatedChild != nil {
				err = errors.Join(ErrHandoffCancellationUnverified, err)
			}
			if runner.nativeBudget() && (root != nil || nativeSelected) {
				return current, true, cancellationReadNoEffect{cause: err}
			}
			return kernel.Snapshot{}, true, err
		}
		if terminalRuntimeStatus(current.Run.Status) {
			if root != nil || nativeSelected {
				if err := runner.reconcileTerminalRootRetirement(ctx, current); err != nil {
					return current, true, err
				}
			}
			if nativeSelected && current.Run.Kind == agent.RunKind {
				coordinator := runner.handoffs.(*handoff.Coordinator)
				if !coordinator.VerifiedLocalDelegationControl(ctx, runner.runtime, delegation, current) {
					return current, true, ErrHandoffCancellationUnverified
				}
			}
			// The original route-specific ownership proof above owns
			// physical settlement semantics. Native Agent checks
			// unresolved Tool/Model intents before reaching here;
			// independently routed Handoffs retain their own external
			// cleanup and reconciliation contract instead of inheriting it.
			return current, true, nil
		}
		if current.Run.Kind == handoff.RemoteAgentRunKind {
			remote := runner.standardRemoteCoordinator()
			if delegatedChild == nil || remote == nil {
				return current, true, ErrHandoffCancellationUnverified
			}
			// The protocol owns the one-shot dispatch CAS and original receipt.
			// A Harness claim cannot grant or recover this physical operation.
			cancelled, cancelErr := remote.CancelRemoteDelegation(ctx, runner.runtime, delegation, parentRun, current)
			if cancelErr != nil {
				return cancelled, true, errors.Join(ErrCancellationOutcomeUnknown, cancelErr)
			}
			verified, verifyErr := runner.verifiedProtocolCancellationOutcome(ctx, current, cancelled)
			if verifyErr != nil || !remote.ObservesRemoteShadow(ctx, runner.runtime, delegation, verified) {
				return current, true, ErrCancellationOutcomeUnknown
			}
			return verified, true, nil
		}
		cancelled, err := runner.runtime.Cancel(ctx, runID, current.Run.Revision, strings.TrimSpace(reason))
		if err == nil && delegatedChild != nil {
			coordinator := runner.handoffs.(*handoff.Coordinator)
			if !handoff.VerifiedChildRun(delegation, parentRun, cancelled) ||
				!terminalRuntimeStatus(cancelled.Run.Status) ||
				!coordinator.VerifiedLocalDelegationControl(ctx, runner.runtime, delegation, cancelled) {
				return current, true, ErrHandoffCancellationUnverified
			}
		}
		if kernel.IsControlNoEffect(err) && errors.Is(err, kernel.ErrConflict) {
			lastNativeNoEffect = err
			continue
		}
		return cancelled, true, err
	}
	if lastNativeNoEffect != nil {
		return kernel.Snapshot{}, false, lastNativeNoEffect
	}
	// Only direct pre-Store native conflicts are retried above.
	return kernel.Snapshot{}, false, kernel.ErrConflict
}

// A protocol receipt must also match the locally committed shadow. The caller
// separately authenticates the original protocol receipt; local terminal state
// alone is never an acknowledgement from the remote peer.
func (runner *Runner) verifiedProtocolCancellationOutcome(
	ctx context.Context, before, returned kernel.Snapshot,
) (kernel.Snapshot, error) {
	if !sameCancellationRunOrigin(before.Run, returned.Run) ||
		!terminalRuntimeStatus(returned.Run.Status) {
		return kernel.Snapshot{}, ErrRuntimeCancellationUnverified
	}
	observed, err := runner.runtime.Load(ctx, before.Run.ID)
	if err != nil || !sameCancellationRunOrigin(before.Run, observed.Run) ||
		observed.Run.Status != returned.Run.Status ||
		!terminalRuntimeStatus(observed.Run.Status) {
		return kernel.Snapshot{}, ErrRuntimeCancellationUnverified
	}
	return observed, nil
}

func sameCancellationRunOrigin(expected, candidate kernel.Run) bool {
	return expected.ID != "" && candidate.ID == expected.ID &&
		candidate.Kind == expected.Kind && candidate.Actor == expected.Actor &&
		candidate.Thread == expected.Thread && candidate.Goal == expected.Goal &&
		candidate.RequestID == expected.RequestID && candidate.ParentRunID == expected.ParentRunID
}

// localHandoffCancellationAuthority proves that a coincidentally present
// Kernel Run belongs to the exact routed child before any local Cancel or
// terminal projection. The immutable Delegation Item names its original
// parent Run, and the child's hashed input supplies its frozen task envelope.
// Missing/corrupt evidence is unknown remote outcome, never local authority.
func (runner *Runner) originalHandoffParent(ctx context.Context, child Invocation) (handoff.Delegation, Invocation, error) {
	c, ok := runner.handoffs.(*handoff.Coordinator)
	return readOriginalHandoffParent(ctx, runner.store, runner.relationReader, child,
		!ok || c.LocalAgent(runner.runtime) != nil || !c.ObservesLocalKernelRunner(runner.runtime))
}

// The native budget binding, negative decision and ordinary child control
// share this exact original Host selection. Only a legacy fixed opaque
// route may lack the complete execution envelope.
func readOriginalHandoffParent(ctx context.Context, store Store, relations ContextRunRelationSource, child Invocation, requireEnvelope bool) (handoff.Delegation, Invocation, error) {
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
	if requireEnvelope && payload.Execution == nil {
		return unverified(ErrConflict)
	}
	if d.NativeLocal || requireEnvelope && relations != nil {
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
		if relations == nil {
			return unverified(ErrConflict)
		}
		edge, err := relations.GetByChild(ctx, child.ExecutionRefID)
		if err != nil || edge.Kind != runrelation.KindDelegation || edge.ParentRunID != parent.ExecutionRefID || edge.ChildRunID != child.ExecutionRefID || edge.OwnerNodeID != d.ID {
			return unverified(errors.Join(ErrConflict, err))
		}
	}
	return d, parent, nil
}

func (runner *Runner) localHandoffCancellationAuthority(ctx context.Context, child Invocation, candidate kernel.Snapshot) (handoff.Delegation, kernel.Run, error) {
	d, parent, err := runner.originalHandoffParent(ctx, child)
	if err != nil {
		return handoff.Delegation{}, kernel.Run{}, err
	}
	source, err := runner.runtime.Load(ctx, parent.ExecutionRefID)
	if err != nil || !handoff.VerifiedChildRun(d, source.Run, candidate) ||
		(d.NativeLocal && !agent.MatchesFrozenOrigin(candidate, child.Input)) {
		return handoff.Delegation{}, kernel.Run{}, errors.Join(ErrHandoffCancellationUnverified, err)
	}
	return d, source.Run, nil
}

func (runner *Runner) syncTerminalDelegations(ctx context.Context, turn Turn, runs map[string]kernel.Snapshot) error {
	items, err := listAllItems(ctx, runner.store, turn.ID)
	if err != nil {
		return err
	}
	for _, item := range items {
		if item.Kind != ItemDelegation || item.Status != ItemStarted {
			continue
		}
		snapshot, found := runs[item.RunID]
		if !found || !terminalRuntimeStatus(snapshot.Run.Status) {
			continue
		}
		var payload delegationItemPayload
		if err = json.Unmarshal(item.Payload, &payload); err != nil {
			return err
		}
		invocation, loadErr := runner.store.GetInvocation(ctx, item.InvocationID)
		if loadErr != nil {
			return loadErr
		}
		delegation := handoff.Delegation{
			ID: payload.DelegationID, MemberID: payload.MemberID, MemberRevision: payload.MemberRevision, ChildRunID: payload.ChildRunID,
			Goal: payload.Goal, Status: handoff.Status(snapshot.Run.Status),
		}
		if payload.Execution != nil {
			delegation = *payload.Execution
		}
		delegation = handoff.ProjectChild(delegation, snapshot)
		_, err = runner.recordDelegationItem(ctx, turn, invocation, delegation, delegationItemStatus(delegation.Status), item.ID)
		if err != nil {
			return err
		}
	}
	return nil
}

// cancelOwnedDescendants uses the same mixed ownership closure as preflight.
// A completed Application intermediary is not a boundary that drops native
// grandchildren, and absent RunRelation capability never selects siblings.
func (runner *Runner) cancelOwnedDescendants(ctx context.Context, turn Turn, rootRunID, reason string) (map[string]kernel.Snapshot, error) {
	root, err := runner.store.GetInvocationByExecutionRefID(ctx, rootRunID)
	if err != nil && !errors.Is(err, ErrNotFound) || err == nil && root.TurnID != turn.ID {
		return nil, errors.Join(ErrConflict, err)
	}
	var invocations []Invocation
	var targets map[string]struct{}
	rootID := ""
	if err == nil && root.ParentItemID == "" {
		rootID = root.ID
		invocations, err = runner.store.ListInvocations(ctx, turn.ID)
	} else {
		invocations, targets, _, err = runner.collectCancellationScope(ctx, turn, rootRunID)
	}
	if err != nil {
		return nil, err
	}
	var selected []Invocation
	var seeds []string
	for _, inv := range invocations {
		if _, owned := targets[inv.ID]; targets != nil && !owned {
			continue
		}
		selected = append(selected, inv)
		if inv.ExecutionRefID != rootRunID && inv.ExecutionRefID != "" {
			seeds = append(seeds, inv.ExecutionRefID)
		}
	}
	_, historical, err := runner.currentCancellationChildren(ctx, turn, rootID, selected)
	if err != nil {
		return nil, err
	}
	delegated, err := runner.delegatedRunIDs(ctx, turn.ID, targets)
	if err != nil {
		return nil, err
	}
	return runner.cancelRelatedRuns(ctx, turn, rootRunID, withoutHistoricalRuns(append(seeds, delegated...), historical), reason)
}

// The original cancellation election and the verified never-dispatched
// Handoff history authorize a product update, not a Kernel Run or receipt.
func (runner *Runner) projectUndispatchedHandoffCancellation(ctx context.Context, child Invocation, reason string) error {
	intent := ctx.Value(cancellationElectionKey{}).(Item) // checked by cancelRuntimeRun
	turn, err := loadVerifiedTurnIdentity(ctx, runner.store, intent.TurnID)
	if err != nil {
		return err
	}
	d, parent, err := runner.originalHandoffParent(ctx, child)
	if err != nil || d.NativeLocal {
		return errors.Join(ErrHandoffCancellationUnverified, err)
	}
	root, err := loadTopLevelInvocation(ctx, runner.store, turn.ID)
	if err != nil {
		return err
	}
	if _, err = verifyFrozenChildAttempts(ctx, runner.store, child, root); err != nil {
		return err
	}
	if !terminalInvocationStatus(child.Status) {
		if child.Status != InvocationAccepted && child.Status != InvocationWaitingInput {
			return ErrExecutionOutcomeUnknown
		}
		child, err = runner.syncInvocationStatus(withOriginalWaitingCancellationWitness(ctx, child), child, InvocationCancelled, "run.cancelled", reason)
		if err != nil {
			return err
		}
	}
	d.Status, d.ErrorCode, d.Error = handoff.Status(child.Status), child.ErrorCode, child.ErrorDetail
	if err = runner.projectChildInvocationOutcome(ctx, child, nil); err != nil {
		return err
	}
	_, err = runner.recordDelegationItem(ctx, turn, parent, d, delegationItemStatus(d.Status), child.ParentItemID)
	return err
}

// An Accepted delegated child that never acquired a physical grant, or whose
// only grants are durably marked rejected BEFORE HandoffStarter, provably did
// not reach its external ChildRunner. Every other grant (including a settled
// Handoff-start receipt) may already represent a running remote effect.
// Cancellation intent is already persisted before this read, so no late
// physical grant can race the no-effect proof.
func (runner *Runner) handoffPhysicalEffectPossible(ctx context.Context, child Invocation) (bool, error) {
	// An unrelated Invocation's empty grant ledger is not no-effect proof
	// for a raw Feature edge occupying the same Run ID. Even this early
	// shortcut must establish that the relation belongs to this Handoff.
	if runner.relationReader != nil {
		relation, err := runner.relationReader.GetByChild(ctx, child.ExecutionRefID)
		if err != nil && !errors.Is(err, runrelation.ErrNotFound) {
			return true, err
		}
		if err == nil {
			item, itemErr := runner.store.GetItem(ctx, child.ParentItemID)
			var payload delegationItemPayload
			if itemErr != nil || json.Unmarshal(item.Payload, &payload) != nil ||
				item.Kind != ItemDelegation || item.TurnID != child.TurnID ||
				relation.Kind != runrelation.KindDelegation ||
				relation.ChildRunID != child.ExecutionRefID ||
				relation.ParentRunID != payload.ParentRunID || relation.OwnerNodeID != payload.DelegationID ||
				payload.ChildRunID != child.ExecutionRefID {
				return true, errors.Join(ErrRuntimeCancellationUnverified, itemErr)
			}
		}
	}
	if _, err := frozenChildRoot(child); err != nil {
		// Pre-hard-cut records lack an authoritative root/Attempt proof.
		// Never infer a safe no-effect outcome from their missing grant.
		return true, errors.Join(ErrHandoffCancellationUnverified, err)
	}
	if d, e := decodeFrozenHandoffDelegation(child.Input); e == nil && d.NativeLocal {
		turn, e := loadVerifiedTurnIdentity(ctx, runner.store, child.TurnID)
		if e != nil {
			return true, e
		}
		_, e = runner.nativeChildDecision(ctx, turn, child)
		if e == nil {
			return false, nil
		}
		if errors.Is(e, kernel.ErrNotFound) || errors.Is(e, kernel.ErrAlreadyExists) {
			return true, nil
		}
		return true, e
	}
	items, err := runner.loadGlobalPhysicalEvidence(ctx, child.TurnID)
	if err != nil {
		return true, err
	}
	return acceptedChildPhysicalEffectPossible(items, child), nil
}

func (runner *Runner) delegatedRunIDs(ctx context.Context, turnID string, targets map[string]struct{}) ([]string, error) {
	items, err := listAllItems(ctx, runner.store, turnID)
	if err != nil {
		return nil, err
	}
	result := make([]string, 0)
	for _, item := range items {
		if _, owned := targets[item.InvocationID]; item.Kind != ItemDelegation || targets != nil && !owned {
			continue
		}
		var payload delegationItemPayload
		if err = json.Unmarshal(item.Payload, &payload); err != nil {
			return nil, err
		}
		if runID := strings.TrimSpace(payload.ChildRunID); runID != "" {
			result = append(result, runID)
		}
	}
	return result, nil
}

func (runner *Runner) cancelRelatedRuns(
	ctx context.Context, turn Turn,
	rootRunID string,
	seedRunIDs []string,
	reason string,
) (map[string]kernel.Snapshot, error) {
	rootRunID = strings.TrimSpace(rootRunID)
	if rootRunID == "" {
		return nil, ErrInvalidRequest
	}
	queue := append([]string{rootRunID}, seedRunIDs...)
	visited := make(map[string]struct{}, len(queue))
	result := make(map[string]kernel.Snapshot)
	for len(queue) > 0 {
		runID := strings.TrimSpace(queue[0])
		queue = queue[1:]
		if _, ok := visited[runID]; ok {
			continue
		}
		visited[runID] = struct{}{}
		if runID != rootRunID {
			snapshot, found, err := runner.cancelRuntimeRun(ctx, turn, runID, reason, nil)
			if err != nil {
				return nil, err
			}
			if found {
				result[runID] = snapshot
			}
		}
		children, err := runner.relatedChildRunIDs(ctx, runID)
		if err != nil {
			return nil, err
		}
		queue = append(queue, children...)
	}
	return result, nil
}

// Apply the same missing-Run proof to direct targets and traversed children.
func (runner *Runner) verifyMissingRelatedCancellation(ctx context.Context, turn Turn, runID, reason string) error {
	proven, err := runner.missingRunCancellation(ctx, turn, runID, &reason)
	if !proven || err != nil {
		return errors.Join(ErrRuntimeCancellationUnverified, err)
	}
	return nil
}

func (runner *Runner) relatedChildRunIDs(ctx context.Context, runID string) ([]string, error) {
	if runner.relationReader == nil {
		return nil, nil
	}
	relations, err := runner.relationReader.ListChildren(ctx, runID)
	if err != nil {
		return nil, err
	}
	result := make([]string, 0, len(relations))
	for _, relation := range relations {
		result = append(result, relation.ChildRunID)
	}
	return result, nil
}

func (runner *Runner) syncInvocationRuns(
	ctx context.Context,
	turn Turn,
	runs map[string]kernel.Snapshot,
) error {
	invocations, err := runner.store.ListInvocations(ctx, turn.ID)
	if err != nil {
		return err
	}
	for _, invocation := range invocations {
		runtimeSnapshot, ok := runs[strings.TrimSpace(invocation.ExecutionRefID)]
		if !ok || strings.TrimSpace(invocation.ParentItemID) == "" {
			continue
		}
		if err = runner.syncChildInvocationWithRetry(ctx, turn, invocation.ID, runtimeSnapshot); err != nil {
			return err
		}
	}
	return nil
}

func (runner *Runner) syncChildInvocationWithRetry(
	ctx context.Context,
	turn Turn,
	invocationID string,
	runtimeSnapshot kernel.Snapshot,
) error {
	for range maxRuntimeSyncRetryAttempts {
		invocation, err := runner.store.GetInvocation(ctx, invocationID)
		if err != nil {
			return err
		}
		if terminalInvocationStatus(invocation.Status) {
			return nil
		}
		_, err = runner.syncChildInvocationSnapshot(ctx, turn, invocation, runtimeSnapshot)
		if errors.Is(err, ErrCancellationOutcomeUnknown) {
			return err
		}
		if !errors.Is(err, ErrConflict) {
			return err
		}
	}
	return ErrConflict
}
