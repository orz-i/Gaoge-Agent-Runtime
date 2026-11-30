package harness

import (
	"context"
	"errors"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

// projectChildRuns repairs product projections from original native Run or
// creation decisions. It never issues an execution command.
func (runner *Runner) projectChildRuns(ctx context.Context, turn Turn) error {
	owners, err := runner.store.ListInvocations(ctx, turn.ID)
	if err != nil {
		return err
	}
	for _, owner := range owners {
		if !isHandoffDelegationInvocation(owner) {
			continue
		}
		root, ok := topLevelInvocation(owners)
		binding, err := frozenChildRoot(owner)
		if !ok || err != nil {
			return errors.Join(ErrConflict, err)
		}
		if binding.attempt() != invocationAttempt(root) {
			continue
		}
		child, _, err := runner.delegationObservation(ctx, owner.ExecutionRefID)
		if errors.Is(err, kernel.ErrNotFound) {
			decision, err := runner.nativeChildDecision(ctx, turn, owner)
			if errors.Is(err, kernel.ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			if _, err = runner.projectUncreatedNativeChild(ctx, turn, owner, decision); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if _, err = runner.syncChildInvocationSnapshot(ctx, turn, owner, child); err != nil {
			return err
		}
	}
	return nil
}
