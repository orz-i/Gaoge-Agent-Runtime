package harness

import (
	"context"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
)

// Budget remains a separately composed ledger port for this fault wrapper.
func (s *receiptFaultStore) LoadBudget(ctx context.Context, scope string) (budget.Ledger, error) {
	return s.Store.(budget.LedgerStore).LoadBudget(ctx, scope)
}
func (s *receiptFaultStore) SaveBudget(ctx context.Context, l budget.Ledger, rev uint64) error {
	return s.Store.(budget.LedgerStore).SaveBudget(ctx, l, rev)
}
