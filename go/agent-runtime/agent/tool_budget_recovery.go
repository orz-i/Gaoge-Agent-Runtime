package agent

import (
	"context"
	"encoding/json"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

// External cancellation is a verified original no-effect receipt, committed
// in the existing recovery transaction. Never independently settle a ledger.
func (r *Runner) planVerifiedToolSettlement(ctx context.Context, q tools.ExecutionRequest, scope string, usage budget.Usage, raw json.RawMessage) (*budget.LedgerMutation, error) {
	a := r.boundedBudget
	if a == nil || scope == "" {
		return nil, ErrToolReceiptMismatch
	}
	l, res, e := a.originalDispatchedTool(ctx, scope, q)
	if e != nil {
		return nil, e
	}
	return budget.PlanLedgerMutation(ctx, l, func(c budget.Coordinator) error { _, err := c.Settle(ctx, scope, res.ID, usage, raw); return err })
}
