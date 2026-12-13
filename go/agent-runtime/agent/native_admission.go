package agent

import (
	"context"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/plugin"
)

// requireNativeAdmission is the final local/Store authorization boundary.
// A completed intent CAS is not permission to enter a callback. Recheck the
// current Context, deadline and Store owner, including after any blocking CAS.
func (r *Runner) requireNativeAdmission(ctx context.Context, run kernel.Run) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if run.DeadlineAt != nil && !r.clock.Now().Before(*run.DeadlineAt) {
		return kernel.ErrDeadline
	}
	if err := r.runtime.RequireExecution(ctx, run.ID); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if run.DeadlineAt != nil && !r.clock.Now().Before(*run.DeadlineAt) {
		return kernel.ErrDeadline
	}
	return nil
}

func (r *Runner) invokeNativeRun(ctx context.Context, source kernel.Snapshot, inv plugin.RunInvocation, next func(context.Context) (kernel.Snapshot, error)) (kernel.Snapshot, error) {
	if source.Run.BudgetScopeID != "" && r.boundedBudget == nil {
		return source, budget.ErrLedgerConflict
	}
	if source.Run.ID != inv.RunID || inv.ParentRunID != source.Run.LogicalParentRunID {
		return source, kernel.ErrExecutionConflict
	}
	// The durable Run binding is the authority, not a newly selected
	// ledger inferred from a pending request. Reject old split-store facts.
	state, e := decodeState(source.State)
	if e != nil {
		return source, e
	}
	if inv, ok := activeModelInvocation(state); ok && inv.SamplingPlan != nil && inv.SamplingPlan.LedgerID != source.Run.BudgetScopeID {
		return source, budget.ErrLedgerConflict
	}
	if a := state.ToolAdmission; a != nil && a.BudgetBound && a.LedgerID != source.Run.BudgetScopeID {
		return source, ErrToolReceiptMismatch
	}

	if err := r.runtime.RequireExecution(ctx, source.Run.ID); err != nil && source.Run.Status != kernel.RunStatusWaitingInput {
		return source, err
	}
	// Settlement uses the original scope even when hydration fails.
	if r.boundedBudget != nil {
		admission, err := r.boundedBudget.admitRun(ctx, inv)
		if err != nil {
			return kernel.Snapshot{}, err
		}
		r.runBudget = admission
	}
	runCtx := ctx
	if r.boundedContext != nil {
		runCtx, e = r.boundedContext.hydrate(ctx, inv)
	}
	var out kernel.Snapshot
	if e == nil {
		out, e = next(runCtx)
	}
	if r.boundedBudget != nil {
		return r.boundedBudget.finishRun(ctx, inv, r.runBudget, out, e)
	}
	return out, e
}
