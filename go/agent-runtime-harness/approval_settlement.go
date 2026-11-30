package harness

import (
	"context"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/plugin"
)

func (r *Runner) recordNativeApprovalDecisions(ctx context.Context, turn Turn, inv Invocation, snapshot kernel.Snapshot) error {
	if snapshot.Run.Kind != "agent" {
		return nil
	}
	if inv.ParentItemID == "" {
		if turn.Status != TurnWaitingInput && inv.Status != InvocationWaitingInput {
			return nil
		}
	} else {
		if !isHandoffDelegationInvocation(inv) {
			return nil
		}
		d, err := decodeFrozenHandoffDelegation(inv.Input)
		if err != nil {
			return err
		}
		if !d.NativeLocal {
			return nil
		}
	}
	decisions, err := r.runtime.NativeApprovalDecisions(ctx, snapshot)
	if err != nil {
		return err
	}
	for _, decision := range decisions {
		item, err := approvalDecisionFact(turn.ID, inv.ID, inv.ExecutionRefID, inv.ParentItemID != "", decision, snapshot.Run.UpdatedAt)
		if err != nil {
			return err
		}
		if _, err = appendItemFact(ctx, r.store, r.turnFeed, item); err != nil {
			return err
		}
	}
	return nil
}

// Approval uses the same Agent control for the root and local children.
func (r *Runner) resolveNativeApproval(ctx context.Context, turn Turn, inv Invocation, source kernel.Snapshot, response plugin.ApprovalResponse) (kernel.Snapshot, error) {
	if err := r.requireInvocationRootModelOutputCeiling(ctx, inv); err != nil {
		return kernel.Snapshot{}, err
	}
	if err := r.originalNativeCommand(ctx, inv); err != nil {
		return kernel.Snapshot{}, err
	}
	if err := r.recordApprovalRequestItem(ctx, turn, inv, source); err != nil {
		return kernel.Snapshot{}, err
	}
	return r.agent.ResolveApproval(ctx, source.Run.ID, source.Run.Revision, response)
}
