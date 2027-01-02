package harness

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

// validateChildRuntimeOwnership proves that a locally executed child belongs
// to the original frozen root/ancestor Attempts and to its own immutable
// physical request. It can read a terminal child/root for reconciliation;
// liveness and physical dispatch grants remain separate responsibilities.
//
// Handoff children use their fixed ChildRunner and delegation receipts, not
// this native Feature validator. No new Store or execution authority is added.
func (runner *Runner) validateChildRuntimeOwnership(
	ctx context.Context, child Invocation, physical kernel.Snapshot,
) error {
	if runner == nil || runner.store == nil || runner.runtime == nil ||
		strings.TrimSpace(child.ParentItemID) == "" || isHandoffDelegationInvocation(child) {
		return ErrConflict
	}
	expectedKind := agent.RunKind
	binding, err := frozenChildRoot(child)
	if err != nil {
		return err
	}
	root, err := runner.store.GetInvocation(ctx, binding.InvocationID)
	if err != nil || root.ID == child.ID || root.ID != binding.InvocationID ||
		root.TurnID != child.TurnID || root.ParentItemID != "" ||
		invocationAttempt(root) != binding.attempt() {
		return ErrConflict
	}
	actor, thread, err := frozenTopLevelInvocationIdentity(root)
	if err != nil {
		return err
	}
	if _, err = verifyFrozenChildAttempts(ctx, runner.store, child, root); err != nil {
		return err
	}
	// The actual root Run must agree with its immutable Harness owner, not
	// merely share its ID with a foreign physical Run. This guards cases
	// where an old child is independently observed after root progression.
	rootRun, err := runner.runtime.Load(ctx, root.ExecutionRefID)
	if err != nil {
		return err
	}
	if err := validateRootRuntimeOwnership(root, rootRun); err != nil {
		return err
	}
	var frozen struct {
		Goal string `json:"goal"`
	}
	if err := json.Unmarshal(child.Input, &frozen); err != nil || strings.TrimSpace(frozen.Goal) == "" {
		return ErrConflict
	}
	if physical.Run.ID != child.ExecutionRefID || physical.Run.Kind != expectedKind ||
		physical.Run.Actor != actor || physical.Run.Thread != thread ||
		physical.Run.Goal != frozen.Goal {
		return ErrConflict
	}
	if child.Attempt == 1 {
		id, idErr := AgentInvocationID(child.TurnID, child.ParentItemID, physical.Run.RequestID)
		if idErr != nil || id != child.ID {
			return ErrConflict
		}
	} else if physical.Run.RequestID != stableID("hretry", child.ID, attemptString(child.Attempt)) {
		return ErrConflict
	}
	return nil
}

func (runner *Runner) requireLiveInvocationParents(ctx context.Context, invocation Invocation) error {
	if invocation.ParentItemID == "" {
		return nil
	}
	proof, err := frozenChildRoot(invocation)
	if err != nil {
		return err
	}
	root, err := runner.loadFrozenChildRoot(ctx, invocation)
	if err != nil {
		return err
	}
	// Derive the same ordered transitive Attempt selection as admission.
	// Do not adopt a current Item owner or permit a missing ancestor.
	parents, err := runner.freezeChildParentAttempts(ctx, invocation.TurnID, invocation.ParentItemID, root, invocation.ID)
	if err != nil || !slices.Equal(parents, proof.Parents) {
		return errors.Join(ErrConflict, err)
	}
	if runner.runtime == nil {
		return ErrConflict
	}
	state, err := runner.runtime.Load(ctx, root.ExecutionRefID)
	if err != nil || state.Run.ID != root.ExecutionRefID || terminalRuntimeStatus(state.Run.Status) {
		return errors.Join(ErrConflict, err)
	}
	return runner.verifyRootForExecution(ctx, root, state)
}
