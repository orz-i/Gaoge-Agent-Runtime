package harness

import (
	"context"
)

func (runner *Runner) selectedRetryPredecessor(ctx context.Context, inv Invocation) (string, error) {
	if inv.Attempt <= 1 {
		return "", nil
	}
	selection, err := nativeRetrySelection(ctx, runner.store, inv)
	return selection.Previous.ExecutionRefID, err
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
