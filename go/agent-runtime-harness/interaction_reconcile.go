package harness

import (
	"context"
	"strings"
)

// InteractionResponseReconciler is the optional, strictly read-only host port
// for recovering a business response whose physical handler completed but
// whose Harness continuation or completion receipt did not commit.
//
// For the immutable Interaction ID and response, known=true certifies that
// the business effect succeeded and returns its verified OutputRefs. A missing,
// partial, failed or ambiguous effect MUST return known=false (or an error).
// The reconciler must never dispatch, replay, or repair the physical effect.
// Harness does not infer success from the Invocation's Running claim.
type InteractionResponseReconciler interface {
	ReconcileInteractionResponse(context.Context, InteractionResponseContext) (result InteractionResponseResult, known bool, err error)
}

// ReconcileInteraction verifies an already-dispatched business callback
// through the host's read-only reconciler, then commits/replays its Harness
// projection. It never calls HandleInteractionResponse again. The caller must
// authorize the owning Turn; this is an explicit operator/host recovery action.
// A newly verified response forwards the ordinary native continuation once;
// subsequent reconciliation is read-only, and explicit Resume remains available.
func (runner *Runner) ReconcileInteraction(
	ctx context.Context, turnID, interactionID string,
) (Snapshot, error) {
	if runner == nil || runner.store == nil || strings.TrimSpace(turnID) == "" || strings.TrimSpace(interactionID) == "" {
		return Snapshot{}, ErrInvalidRequest
	}
	interaction, err := runner.store.GetInteraction(ctx, strings.TrimSpace(interactionID))
	if err != nil {
		return Snapshot{}, err
	}
	if interaction.TurnID != strings.TrimSpace(turnID) || interaction.Status != InteractionResolved || len(interaction.Response) == 0 {
		return Snapshot{}, ErrConflict
	}
	turn, err := loadVerifiedTurn(ctx, runner.store, interaction.TurnID)
	if err != nil {
		return Snapshot{}, err
	}
	if err := runner.requireFrozenAdmission(ctx, turn); err != nil {
		return Snapshot{}, err
	}
	return runner.continueResolvedInteraction(ctx, interaction, true)
}
