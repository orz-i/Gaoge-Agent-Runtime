package harness

import (
	"context"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
)

// retryBudgetAdmission is private to the original Harness Runner. SQL and
// Memory Stores may read its exact binding, but ordinary Store callers
// cannot mint it from public Invocation fields or an existing ledger row.
type retryBudgetAdmission struct {
	turnID, invocationID, previousRunID, nextRunID string
	attempt                                        int
	ledger                                         budget.Ledger
}
type retryBudgetAdmissionKey struct{}

// withNativeRetryBudget preflights the original native ledger without writing
// it. Host CAS selects the Attempt; Kernel creation alone admits its budget.
func (runner *Runner) withNativeRetryBudget(ctx context.Context, turn Turn, original Invocation, nextRunID string) (context.Context, error) {
	l, err := runner.frozenTurnBudget(ctx, turn)
	if err != nil || l == nil {
		return ctx, err
	}
	if !runner.nativeBudget() {
		return ctx, ErrConflict
	}
	if _, err = budget.PlanRootRetry(*l, original.ID, original.ExecutionRefID, nextRunID, original.Attempt+1); err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, retryBudgetAdmissionKey{}, retryBudgetAdmission{
		turnID: turn.ID, invocationID: original.ID,
		previousRunID: original.ExecutionRefID, nextRunID: nextRunID,
		attempt: original.Attempt + 1, ledger: budget.CloneLedger(*l),
	}), nil
}

// RetryBudgetForStore supplies only the original native observation for the
// exact Host selection. No Store retry transaction writes accounting facts.
func RetryBudgetForStore(ctx context.Context, original Invocation, nextRunID string, budgetRequired bool) (*budget.Ledger, error) {
	value, exists := ctx.Value(retryBudgetAdmissionKey{}).(retryBudgetAdmission)
	if !exists {
		if budgetRequired {
			return nil, ErrConflict
		}
		return nil, nil
	}
	if !budgetRequired {
		return nil, ErrConflict
	}
	if value.turnID != original.TurnID || value.invocationID != original.ID ||
		value.previousRunID != original.ExecutionRefID || value.nextRunID != nextRunID ||
		value.attempt != original.Attempt+1 || original.Attempt < 1 || original.ParentItemID != "" {
		return nil, ErrConflict
	}
	ledger := budget.CloneLedger(value.ledger)
	return &ledger, nil
}

// nativeRetrySelection returns the original Store-owned Host selection.
// The immutable transition already exists; never derive a new RunID here.
func nativeRetrySelection(ctx context.Context, store Store, inv Invocation) (rootRetryTransition, error) {
	var selection rootRetryTransition
	fact, err := store.GetItem(ctx, stableID("hrootretry", inv.ID, attemptString(inv.Attempt)))
	if err != nil {
		return selection, err
	}
	return retrySelectionFromFact(inv, fact)
}

func retrySelectionFromItems(inv Invocation, items []Item) (rootRetryTransition, error) {
	var source Item
	id := stableID("hrootretry", inv.ID, attemptString(inv.Attempt))
	for _, item := range items {
		if item.ID == id {
			if source.ID != "" {
				return rootRetryTransition{}, ErrConflict
			}
			source = item
		}
	}
	if source.ID == "" {
		return rootRetryTransition{}, ErrNotFound
	}
	return retrySelectionFromFact(inv, source)
}

func retrySelectionFromFact(inv Invocation, fact Item) (rootRetryTransition, error) {
	var selection rootRetryTransition
	if fact.ID != stableID("hrootretry", inv.ID, attemptString(inv.Attempt)) || fact.Seq == 0 || fact.TurnID != inv.TurnID || fact.InvocationID != inv.ID || fact.RunID != inv.ExecutionRefID ||
		fact.ParentItemID != RootRetryTransitionParentItemID || fact.Kind != ItemDiagnostic || fact.Status != ItemCompleted ||
		!decodeTypedAuthorityJSON(fact.Payload, &selection) || selection.Version != 1 || selection.Next != invocationAttempt(inv) ||
		selection.Previous.InvocationID != inv.ID || selection.Previous.Attempt != inv.Attempt-1 || !validChildAttempt(selection.Previous) ||
		selection.Previous.ExecutionRefID == inv.ExecutionRefID || selection.InputHash != inv.InputHash {
		return selection, ErrConflict
	}
	return selection, nil
}
