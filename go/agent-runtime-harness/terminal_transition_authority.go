package harness

import (
	"context"
	"errors"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

// terminalTransitionWitness is a private, ephemeral admission capability.
// Only the original Runner call path that observed a Kernel terminal result
// or a conclusively no-effect Start can mint one. The Store checks this together with original durable facts in
// the same Turn CAS; neither a terminal Status nor a settled dispatch receipt
// can manufacture this capability.
type terminalTransitionWitness struct {
	turnID, invocationID, runID string
	attempt                     int
	target                      TurnStatus
}

type terminalTransitionWitnessKey struct{}

func withTerminalWitness(ctx context.Context, owner Invocation, target TurnStatus) context.Context {
	return context.WithValue(ctx, terminalTransitionWitnessKey{}, terminalTransitionWitness{
		turnID: owner.TurnID, invocationID: owner.ID,
		runID: owner.ExecutionRefID, attempt: owner.Attempt, target: target,
	})
}

// withOriginalKernelTerminalWitness can only be issued from the
// original ownership-verified Kernel Snapshot path. The full frozen
// ownership checks are performed by the caller before this method.
func withOriginalKernelTerminalWitness(
	ctx context.Context, owner Invocation, snapshot kernel.Snapshot,
) (context.Context, error) {
	target, err := turnStatusFromRuntime(snapshot.Run.Status)
	if err != nil || !terminalTurnStatus(target) ||
		snapshot.Run.ID == "" || snapshot.Run.ID != owner.ExecutionRefID {
		return ctx, ErrConflict
	}
	return withTerminalWitness(ctx, owner, target), nil
}

// withOriginalNoEffectTerminalWitness is for the physical Start error
// boundary after the invoked adapter positively proves no effect. It is
// never a wrapper for an ordinary/ambiguous external error.
func withOriginalNoEffectTerminalWitness(
	ctx context.Context, owner Invocation, proofErr error,
) (context.Context, error) {
	if !isDispatchProvenNoEffect(proofErr) {
		return ctx, ErrConflict
	}
	return withTerminalWitness(ctx, owner, TurnFailed), nil
}

// withOriginalWaitingCancellationWitness is issued solely after the
// selected waiting Invocation wins cancellation admission. It is not
// transferable to another sibling Invocation, even in the same Turn.
func withOriginalWaitingCancellationWitness(ctx context.Context, owner Invocation) context.Context {
	return withTerminalWitness(ctx, owner, TurnCancelled)
}

// VerifiedInvocationTerminalWitness reads an otherwise unforgeable private
// admission token. SQL adapters may inspect it but cannot construct it.
// It binds the *exact* owner Run, Invocation, Turn and terminal outcome.
func VerifiedInvocationTerminalWitness(ctx context.Context, owner Invocation, target InvocationStatus) bool {
	return terminalWitnessMatches(ctx, owner, turnStatusFromInvocation(target))
}

func VerifiedTurnTerminalWitness(ctx context.Context, root Invocation, target TurnStatus) bool {
	return root.ParentItemID == "" && terminalWitnessMatches(ctx, root, target)
}

func terminalWitnessMatches(ctx context.Context, owner Invocation, target TurnStatus) bool {
	proof, ok := ctx.Value(terminalTransitionWitnessKey{}).(terminalTransitionWitness)
	return ok && terminalTurnStatus(target) && proof.target == target &&
		proof.turnID != "" && proof.invocationID != "" && proof.runID != "" &&
		proof.turnID == owner.TurnID && proof.invocationID == owner.ID && proof.runID == owner.ExecutionRefID && proof.attempt == owner.Attempt
}

func turnStatusFromInvocation(status InvocationStatus) TurnStatus {
	switch status {
	case InvocationCompleted:
		return TurnCompleted
	case InvocationFailed:
		return TurnFailed
	case InvocationCancelled:
		return TurnCancelled
	case InvocationAccepted, InvocationRunning, InvocationWaitingInput, InvocationPausedBudget:
		return ""
	default:
		return ""
	}
}

// ValidTurnTerminalDescendants checks the original owning Turn's durable
// child Invocations under the same Turn-serializing Store admission lock.
// A completed/failed/cancelled root cannot silently declare its Turn final
// while a separately claimed child is still Accepted, Running, Waiting or
// Paused. Root Kernel snapshots do not prove descendant completion.
func ValidTurnTerminalDescendants(root Invocation, owners []Invocation, items []Item) bool {
	return ValidTurnTerminalDescendantsWithBudget(root, owners, items, nil)
}

// ValidTurnTerminalDescendantsWithBudget consumes the same immutable Attempt
// ancestry as cancellation. The optional original ledger is read under the
// owning Store Turn lock; historical children never bind to the new Root.
func ValidTurnTerminalDescendantsWithBudget(root Invocation, owners []Invocation, items []Item, ledger *budget.Ledger) bool {
	if root.ID == "" || root.TurnID == "" || root.ParentItemID != "" {
		return false
	}
	return validateChildEffects(owners, items, root, ledger, true, false) == nil
}

// ValidTurnTerminalTransition checks original immutable state, intended
// outcome, the exact root source and private one-operation witness. This is
// the *single* transition rule shared by Memory and SQL terminal CAS. It
// does not itself assert that outstanding Host/Dispatch/Cancel effects are
// settled: those independent durable predicates are checked under the
// same Store lock by the caller.
func ValidTurnTerminalTransition(ctx context.Context, current, requested Turn, root Invocation) bool {
	if current.ID != requested.ID || !sameTurnIdentity(current, requested) ||
		current.Status == "" || !terminalTurnStatus(requested.Status) {
		return false
	}
	if terminalTurnStatus(current.Status) {
		return current.Status == requested.Status
	}
	if root.TurnID != requested.ID {
		return false
	}
	// A single Agent root cannot terminalize a different Turn outcome.
	if root.Status != invocationStatusFromTurn(requested.Status) {
		return false
	}
	return VerifiedTurnTerminalWitness(ctx, root, requested.Status)
}

// The same native terminal observation authorizes a new product Attempt;
// no independent retry witness or physical grant exists in Harness.
func withOriginalKernelRetryWitness(
	ctx context.Context, owner Invocation, snapshot kernel.Snapshot,
) (context.Context, error) {
	if !retryableInvocationStatus(owner.Status) ||
		TurnStatus(snapshot.Run.Status) != turnStatusFromInvocation(owner.Status) ||
		owner.Attempt < 1 {
		return ctx, ErrConflict
	}
	return withOriginalKernelTerminalWitness(ctx, owner, snapshot)
}

// withOriginalRetryAuthority performs the read-only Kernel side of a
// subsequent Retry before Store attempts atomic Attempt rotation. The
// original physical Run may be missing ONLY when the Store's durable exact
// Start no-effect or no-physical-effect path independently permits Retry.
// Any existing Running/Waiting/Paused Kernel Run categorically forbids a
// second physical execution, even if historical Harness rows say Failed.
func (runner *Runner) withOriginalRetryAuthority(
	ctx context.Context, turn Turn, owner Invocation,
) (context.Context, error) {
	if runner == nil || runner.runtime == nil || owner.ExecutionRefID == "" || owner.ParentItemID != "" {
		return ctx, ErrConflict
	}
	snapshot, err := runner.runtime.Load(ctx, owner.ExecutionRefID)
	if errors.Is(err, kernel.ErrNotFound) {
		d, native, e := runner.readUncreatedRootDecision(ctx, turn, owner)
		if e != nil || !native || invocationStatusFromTurn(TurnStatus(d.Status)) != owner.Status {
			return ctx, errors.Join(ErrConflict, e)
		}
		return withTerminalWitness(ctx, owner, TurnStatus(d.Status)), nil
	}
	if err != nil {
		return ctx, err
	}
	if !terminalRuntimeStatus(snapshot.Run.Status) {
		return ctx, ErrConflict
	}
	if err := validateRootRuntimeOwnership(owner, snapshot); err != nil {
		return ctx, err
	}
	return withOriginalKernelRetryWitness(ctx, owner, snapshot)
}

// Retry accepts the original native Run terminal witness or committed
// negative creation decision, never a Host dispatch fact.
func RetryOriginalOperationEvidenceValid(ctx context.Context, items []Item, owner Invocation) bool {
	// A historical first-party dispatch is not a valid new-profile fact.
	for _, item := range items {
		if item.ParentItemID == ExecutionDispatchParentItemID && item.InvocationID == owner.ID {
			return false
		}
	}
	return retryableInvocationStatus(owner.Status) && VerifiedInvocationTerminalWitness(ctx, owner, owner.Status)
}

// Product terminal state is a projection of the original Runtime observation.
func ValidInvocationTerminalTransition(ctx context.Context, current, requested Invocation) bool {
	if current.ID != requested.ID || !sameInvocationIdentity(current, requested) ||
		current.ExecutionRefID != requested.ExecutionRefID || !terminalInvocationStatus(requested.Status) {
		return false
	}
	if terminalInvocationStatus(current.Status) {
		return current.Status == requested.Status
	}
	return VerifiedInvocationTerminalWitness(ctx, current, requested.Status)
}
