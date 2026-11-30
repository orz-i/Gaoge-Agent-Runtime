package agent

import (
	"context"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/plugin"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

// Context and Budget are selected through their explicit, fixed stages.
func selectFirstPartyStages(d *Dependencies) error {
	if !validBoundedBudgetComposition(*d) || !validBoundedContextComposition(*d) {
		return ErrInvalidRequest
	}
	if summary := d.ContextSummary; summary != nil {
		if !validSummaryComposition(*d) {
			return ErrInvalidRequest
		}
		d.BoundedContext = summary.bounded
	}
	return nil
}

// Private continuations connect only the fixed Runtime stages. They are not
// registration points and never cross a Host extension boundary.
type runContinuation func(context.Context) (kernel.Snapshot, error)
type toolCall func(context.Context) (tools.ExecutionResult, error)

// Original Budget scope, Context hydration, native operation, then settlement.
func (r *Runner) invokeFirstPartyRun(ctx context.Context, inv plugin.RunInvocation, terminal runContinuation) (out kernel.Snapshot, err error) {
	b := r.boundedBudget
	if b == nil {
		return r.invokeContextRun(ctx, inv, terminal)
	}
	admission, err := b.admitRun(ctx, inv)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	r.runBudget = admission
	out, err = r.invokeContextRun(ctx, inv, terminal)
	return b.finishRun(ctx, inv, admission, out, err)
}

func (r *Runner) invokeContextRun(ctx context.Context, inv plugin.RunInvocation, terminal runContinuation) (out kernel.Snapshot, err error) {
	a := r.boundedContext
	if a == nil {
		return terminal(ctx)
	}
	hydrated, err := a.hydrate(ctx, inv)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	return terminal(hydrated)
}

func (r *Runner) invokeProjectedTool(ctx context.Context, inv plugin.ToolInvocation, terminal toolCall) (out tools.ExecutionResult, err error) {
	a := r.toolTimeline
	if a == nil {
		return terminal(ctx)
	}
	scope, started, projectionErr := a.start(ctx, inv)
	out, err = terminal(ctx)
	if projectionErr == nil {
		a.finish(ctx, scope, started, inv, tools.CloneExecutionResult(out), err)
	}
	return out, err
}
