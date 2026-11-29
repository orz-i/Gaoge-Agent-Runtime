package agent

import (
	"context"
	"encoding/json"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

func originalSettledToolReservation(ledger budget.Ledger, q tools.ExecutionRequest) (budget.Reservation, error) {
	id := "tool:" + q.RunID + ":" + q.Call.ID
	res := ledger.Reservations[id]
	_, registered := ledger.Runs[q.RunID]
	if !registered || ledger.ID == "" || res.ID != id || res.RunID != q.RunID || res.RequestHash != kernel.Digest(q) ||
		res.Status != budget.ReservationSettled || !res.Dispatched || res.Active ||
		res.Requested != (budget.Usage{ToolCalls: 1}) || res.Usage != (budget.Usage{ToolCalls: 1}) || !json.Valid(res.Receipt) {
		return budget.Reservation{}, ErrToolReceiptMismatch
	}
	return res, nil
}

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
