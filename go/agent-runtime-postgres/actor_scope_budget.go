package postgres

import (
	"context"
	"errors"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget/sqlledger"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

// Check complete ledger membership, even for a terminal host observation.
// An unfinished Run requires one exact, independently proven refusal.
func (s *ActorScope) checkBudgets(ctx context.Context, holds map[string]budget.Reservation) error {
	reader := sqlledger.Store{DB: s.tx.Statement.ConnPool, Lock: true}
	counts := make(map[string]int, len(s.budgetIDs))
	for _, run := range s.Runs {
		counts[run.BudgetScopeID]++
	}
	for _, id := range s.budgetIDs {
		l, err := reader.LoadBudget(ctx, id)
		if errors.Is(err, budget.ErrLedgerNotFound) || errors.Is(err, budget.ErrLedgerConflict) {
			return kernel.ErrConflict
		}
		if err != nil {
			return err
		}
		if counts[id] == 0 || counts[id] != len(l.Runs) || !budget.ValidLimits(l.Limits) || !s.validBudgetRuns(l, holds) || !s.validReservations(l, holds) {
			return kernel.ErrConflict
		}
	}
	return nil
}

func (s *ActorScope) validBudgetRuns(l budget.Ledger, holds map[string]budget.Reservation) bool {
	for id, binding := range l.Runs {
		run, ok := s.Runs[id]
		if !ok || run.BudgetScopeID != l.ID || run.LogicalParentRunID != binding.ParentRunID {
			return false
		}
		if h, declined := holds[id]; declined {
			if l.Cancelled || l.CancelledRuns[id] || l.FinishedRuns[id] || !matchesPendingHold(h, l.Reservations[h.ID]) {
				return false
			}
		} else if !l.FinishedRuns[id] {
			return false
		}
	}
	for id := range l.CancelledRuns {
		if _, ok := l.Runs[id]; !ok {
			return false
		}
	}
	for id := range l.FinishedRuns {
		if _, ok := l.Runs[id]; !ok {
			return false
		}
	}
	for id, retry := range l.RootRetries {
		if s.Runs[id].BudgetScopeID != l.ID || s.Runs[retry.OriginalRunID].BudgetScopeID != l.ID {
			return false
		}
	}
	return true
}

func (s *ActorScope) validReservations(l budget.Ledger, holds map[string]budget.Reservation) bool {
	for id, r := range l.Reservations {
		if id != r.ID || s.Runs[r.RunID].BudgetScopeID != l.ID || r.Active ||
			(r.Status != budget.ReservationSettled && r.Status != budget.ReservationReleased && !matchesPendingHold(holds[r.RunID], r)) {
			return false
		}
	}
	return true
}

func matchesPendingHold(h, r budget.Reservation) bool {
	return h.ID != "" && r.ID == h.ID && r.RunID == h.RunID && r.RequestHash == h.RequestHash && r.PhysicalRequestHash == h.PhysicalRequestHash &&
		r.Requested == h.Requested && r.Status == budget.ReservationHeld && r.Dispatched && !r.Active && len(r.Receipt) == 0 && r.Usage == (budget.Usage{})
}
