package harness

import (
	"context"
	"errors"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/plugin"
)

// Approval Items project the committed original Runtime approval journal.
func approvalProjection(turnID, invID, runID string, subtask bool, a kernel.ManagedApprovalDecision, request Item, children []Item, after uint64, now time.Time) (Item, bool, error) {
	decision, err := approvalDecisionFact(turnID, invID, runID, subtask, a, now)
	if err != nil {
		return Item{}, false, err
	}
	var pending approvalRequestItemPayload
	if request.ID != decision.ParentItemID || request.Kind != ItemApproval || request.Status != ItemWaiting ||
		request.TurnID != turnID || request.InvocationID != invID || request.RunID != runID ||
		request.Seq == 0 || !decodeTypedAuthorityJSON(request.Payload, &pending) ||
		pending.CheckpointID != a.CheckpointID || pending.Subtask != subtask || pending.ToolCallID == "" || pending.ToolKey == "" {
		return Item{}, false, ErrConflict
	}
	switch len(children) {
	case 0:
		return decision, false, nil
	case 1:
		existing := children[0]
		if existing.Seq <= max(request.Seq, after) || !sameItemIdentity(existing, decision) {
			return Item{}, false, ErrConflict
		}
		return decision, true, nil
	default:
		return Item{}, false, ErrConflict
	}
}

func verifyNativeApprovalProjection(turnID, invID, runID string, a kernel.ManagedApprovalDecision, items []Item) error {
	parent := stableID("hia", turnID, a.CheckpointID)
	var request Item
	var children []Item
	for _, item := range items {
		if item.ID == parent {
			request = item
		}
		if item.ParentItemID == parent {
			children = append(children, item)
		}
	}
	_, _, err := approvalProjection(turnID, invID, runID, false, a, request, children, 0, time.Time{})
	return err
}

func (r *Runner) readNativeApprovalProjection(ctx context.Context, turn Turn, inv Invocation, a kernel.ManagedApprovalDecision, now time.Time) (Item, bool, error) {
	parent := stableID("hia", turn.ID, a.CheckpointID)
	request, err := r.store.GetItem(ctx, parent)
	if err != nil {
		return Item{}, false, err
	}
	children, err := r.store.ListItemChildren(ctx, parent, ItemChildProofAll)
	if err != nil {
		return Item{}, false, err
	}
	return approvalProjection(turn.ID, inv.ID, inv.ExecutionRefID, inv.ParentItemID != "", a, request, children, 0, now)
}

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
		item, exists, err := r.readNativeApprovalProjection(ctx, turn, inv, decision, snapshot.Run.UpdatedAt)
		if err != nil {
			return err
		}
		if !exists {
			if _, err = appendItemFact(ctx, r.store, r.turnFeed, item); err != nil {
				return err
			}
		}
	}
	return nil
}

// Root and child approvals bind the same original journal request before
// invoking the callback. Legacy parented children keep their Host request.
func (r *Runner) prepareApprovalDispatch(ctx context.Context, turn Turn, inv Invocation, source kernel.Snapshot, a kernel.ManagedApprovalDecision) (context.Context, bool, error) {
	if inv.ParentItemID != "" && source.Run.ParentRunID != "" {
		return ctx, false, nil
	}
	if err := r.recordApprovalRequestItem(ctx, turn, inv, source); err != nil {
		return ctx, false, err
	}
	return ctx, true, nil
}

func (r *Runner) approvalCallback(source kernel.Snapshot, decision plugin.ApprovalDecision, comment string) func(context.Context) (kernel.Snapshot, error) {
	return func(ctx context.Context) (kernel.Snapshot, error) {
		return r.agent.ResolveApproval(ctx, source.Run.ID, source.Run.Revision, plugin.ApprovalResponse{Decision: decision, Comment: comment})
	}
}

// The original native approval gate, not a Host Dispatch, elects control.
// Root and independently owned local Named Agents consume the same journal.
func (r *Runner) resolveNativeApproval(ctx context.Context, native *agent.Runner, turn Turn, inv Invocation, source kernel.Snapshot, a kernel.ManagedApprovalDecision, physical func(context.Context) (kernel.Snapshot, error)) (kernel.Snapshot, error) {
	if err := r.requireInvocationRootModelOutputCeiling(ctx, inv); err != nil {
		return kernel.Snapshot{}, err
	}
	if err := r.originalNativeCommand(ctx, inv); err != nil {
		return kernel.Snapshot{}, errors.Join(ErrConflict, err)
	}
	if _, exists, err := r.readNativeApprovalProjection(ctx, turn, inv, a, source.Run.UpdatedAt); err != nil || exists {
		return kernel.Snapshot{}, errors.Join(ErrConflict, err)
	}
	result, outcome, err := r.observeNativeCommand(ctx, native, inv, "resolve-approval", &a, physical)
	if inv.ParentItemID != "" && err == nil && (!outcome.Matches(inv.ExecutionRefID, plugin.RunResolveApproval) || outcome.Kind() == agent.PhysicalCallCreated || outcome.Kind() == agent.PhysicalCallNotEntered) {
		return kernel.Snapshot{}, ErrExecutionOutcomeUnknown
	}
	return result, err
}
