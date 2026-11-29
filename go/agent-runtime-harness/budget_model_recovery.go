package harness

import (
	"context"
	"strings"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
)

// VerifyModelOutcome is an explicitly composed, read-only source of the
// original ledger receipt. It neither registers ancestry nor reserves, bills,
// projects, dispatches, or invokes a middleware chain. The request is the
// exact frozen physical input to the Provider, after all sampling restrictions.
func (authority *BudgetAuthority) VerifyModelOutcome(ctx context.Context, request model.Request) (model.Response, error) {
	if authority == nil || strings.TrimSpace(request.RunID) == "" || strings.TrimSpace(request.InvocationID) == "" {
		return model.Response{}, ErrInvalidRequest
	}
	run, err := authority.dependencies.Runtime.Load(ctx, request.RunID)
	if err != nil {
		return model.Response{}, err
	}
	ledger, err := kernel.LoadRunBudget(ctx, authority.dependencies.Ledgers, run.Run)
	if err != nil {
		return model.Response{}, err
	}
	if _, ok := ledger.Runs[request.RunID]; !ok {
		return model.Response{}, ErrConflict
	}
	hash, err := model.PhysicalRequestHash(request)
	if err != nil {
		return model.Response{}, err
	}
	id := "model:" + request.InvocationID
	receipt, ok := ledger.Reservations[id]
	if !ok || receipt.ID != id || receipt.RunID != request.RunID || receipt.PhysicalRequestHash != hash || receipt.Status != budget.ReservationSettled || !receipt.Dispatched || len(receipt.Receipt) == 0 {
		return model.Response{}, ErrConflict
	}
	return budget.DecodeModelReceipt(receipt)
}
