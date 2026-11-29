package harness_test

import (
	"context"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
)

func (s *resumeTurnFaultStore) LoadBudget(ctx context.Context, id string) (budget.Ledger, error) {
	return s.Store.(budget.LedgerStore).LoadBudget(ctx, id)
}
func (s *resumeTurnFaultStore) SaveBudget(ctx context.Context, l budget.Ledger, rev uint64) error {
	return s.Store.(budget.LedgerStore).SaveBudget(ctx, l, rev)
}
