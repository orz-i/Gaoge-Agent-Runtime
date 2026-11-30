package harness

import (
	"context"
	"errors"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

func (runner *Runner) loadTurnBudget(ctx context.Context, turn Turn) (*budget.Ledger, error) {
	if runner.budgets == nil {
		return nil, nil
	}
	ledger, err := runner.budgets.loadLedger(ctx, turn.ID)
	if errors.Is(err, budget.ErrLedgerNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &ledger, nil
}

// Frozen selection and the actual ledger must agree before executable control.
// An unused authority does not create an accounting obligation.
func (runner *Runner) frozenTurnBudget(ctx context.Context, turn Turn) (*budget.Ledger, error) {
	config, err := loadSealedConfig(ctx, runner.store, turn.ConfigSnapshotID)
	if err != nil {
		return nil, err
	}
	ledger, err := runner.loadTurnBudget(ctx, turn)
	if err != nil {
		return nil, err
	}
	// Before the first native Create there is deliberately no ledger. Only
	// this exact, still-Accepted root selection may lack both a Run and a
	// creation decision. Existing Runs, retries and negative decisions must
	// retain their original accounting history.
	if config.TurnID == turn.ID && config.SharedBudget != nil && ledger == nil && runner.nativeBudget() {
		root, err := loadTopLevelInvocation(ctx, runner.store, turn.ID)
		if err != nil {
			return nil, err
		}
		if root.Attempt == 1 && root.Status == InvocationAccepted {
			_, runErr := runner.runtime.Load(ctx, root.ExecutionRefID)
			_, decisionErr := runner.runtime.LoadCreationDecision(ctx, root.ExecutionRefID)
			if errors.Is(runErr, kernel.ErrNotFound) && errors.Is(decisionErr, kernel.ErrNotFound) {
				return nil, nil
			}
			if runErr != nil && !errors.Is(runErr, kernel.ErrNotFound) {
				return nil, runErr
			}
			if decisionErr != nil && !errors.Is(decisionErr, kernel.ErrNotFound) {
				return nil, decisionErr
			}
		}
	}
	if config.TurnID != turn.ID || (config.SharedBudget == nil) != (ledger == nil) ||
		ledger != nil && (ledger.ID != turn.ID || ledger.Limits != *config.SharedBudget) {
		return nil, ErrExecutionOutcomeUnknown
	}
	return ledger, nil
}

// nativeBudget is selected by the standard first-party composition; the
// same Runtime owns effect admission, receipt and local cancellation.
func (runner *Runner) nativeBudget() bool {
	return runner.budgets != nil && runner.budgets.dependencies.Runtime == runner.runtime
}
