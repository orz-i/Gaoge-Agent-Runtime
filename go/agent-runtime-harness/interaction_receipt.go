package harness

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// A resolved Interaction becomes a dispatch grant before the physical Host
// response callback. A separate immutable Item within the existing Harness
// Timeline records only that the callback subsequently returned successfully,
// not that its Kernel continuation committed. Cancellation must distinguish
// those boundaries even when the top-level Turn has changed independently.
func verifiedInteractionResponseItemID(interactionID string) string {
	return stableID("hbizverified", interactionID)
}

func (runner *Runner) recordVerifiedInteractionResponse(
	ctx context.Context, interaction Interaction, invocation Invocation,
) (bool, error) {
	if interaction.Status != InteractionResolved ||
		interaction.TurnID != invocation.TurnID ||
		interaction.InvocationID != invocation.ID ||
		invocation.Status != InvocationRunning {
		return false, ErrConflict
	}
	payload, err := json.Marshal(struct {
		InteractionID string `json:"interactionID"`
		Boundary      string `json:"boundary"`
	}{
		InteractionID: interaction.ID, Boundary: "host_response_verified",
	})
	if err != nil {
		return false, err
	}
	now := runner.clock.Now().UTC()
	_, fresh, err := appendItemFactWithAdmission(ctx, runner.store, runner.turnFeed, Item{
		ID:           verifiedInteractionResponseItemID(interaction.ID),
		TurnID:       interaction.TurnID,
		Kind:         ItemDiagnostic,
		Status:       ItemCompleted,
		RunID:        invocation.ExecutionRefID,
		InvocationID: invocation.ID,
		ParentItemID: stableID("hinteractionitem", interaction.ID, string(InteractionResolved)),
		Payload:      payload,
		CreatedAt:    now, UpdatedAt: now,
	})
	return fresh, err
}

// The saved completion Item is an authoritative Host business callback receipt,
// not proof that the owning Runtime resumed. Check the exact Interaction and
// Invocation; an unrelated receipt may never release this effect's fence.
// A Host callback receipt is an immutable, original-owner-bound physical
// fact. Its strict predicate is shared by cancellation/continuation reads
// and the Store's domain-specific admission checks.
func verifiedHostInteractionResponse(interaction Interaction, invocation Invocation, item Item) bool {
	if interaction.ID == "" || interaction.TurnID == "" || interaction.Status != InteractionResolved ||
		interaction.InvocationID != invocation.ID || invocation.ID == "" ||
		invocation.TurnID != interaction.TurnID || invocation.ExecutionRefID == "" ||
		item.ID != verifiedInteractionResponseItemID(interaction.ID) ||
		item.TurnID != interaction.TurnID || item.Kind != ItemDiagnostic ||
		item.Status != ItemCompleted || item.InvocationID != invocation.ID ||
		item.RunID != invocation.ExecutionRefID ||
		item.ParentItemID != stableID("hinteractionitem", interaction.ID, string(InteractionResolved)) {
		return false
	}
	receipt, ok := authorityStringFields(item.Payload, "interactionID", "boundary")
	return ok && receipt["interactionID"] == interaction.ID &&
		receipt["boundary"] == "host_response_verified"
}

// The original Interaction source Item is an immutable Host fact in its
// own right. Both Waiting and Resolved source projections have one exact
// deterministic ID, original owner and complete response/presentation bytes.
func verifiedInteractionSource(item Item, interaction Interaction, invocation Invocation) bool {
	var requiredStatus ItemStatus
	switch interaction.Status {
	case InteractionWaiting:
		requiredStatus = ItemWaiting
	case InteractionResolved:
		requiredStatus = ItemCompleted
	default:
		return false
	}
	if item.ID != stableID("hinteractionitem", interaction.ID, string(interaction.Status)) ||
		item.TurnID != interaction.TurnID || item.Kind != ItemInteraction ||
		item.Status != requiredStatus || item.InvocationID != invocation.ID ||
		item.ParentItemID != interaction.ParentItemID || item.RunID != "" ||
		item.Seq == 0 || invocation.TurnID != interaction.TurnID {
		return false
	}
	original, err := interactionItemPayload(interaction)
	return err == nil && sameUniqueAuthorityJSON(item.Payload, original)
}

func verifiedResolvedInteractionSource(item Item, interaction Interaction, invocation Invocation) bool {
	return interaction.Status == InteractionResolved &&
		verifiedInteractionSource(item, interaction, invocation)
}

func hasVerifiedInteractionResponse(items []Item, interaction Interaction, invocation Invocation) bool {
	var receipt, source Item
	receipts, sources, sourceChildren := 0, 0, 0
	sourceID := stableID("hinteractionitem", interaction.ID, string(InteractionResolved))
	for _, item := range items {
		if item.ParentItemID == verifiedInteractionResponseItemID(interaction.ID) ||
			item.ID == stableID("hcontclaim", interaction.ID) || item.ID == stableID("hcontdone", interaction.ID) ||
			item.ParentItemID == stableID("hcontclaim", interaction.ID) {
			return false
		}
		if item.ID == verifiedInteractionResponseItemID(interaction.ID) {
			receipts++
			receipt = item
		}
		if item.ID == sourceID {
			sources++
			source = item
		}
		// Only Host diagnostic response facts and reserved response IDs
		// are competing authority; ordinary Artifact children of an
		// Interaction source remain application data (as in Handoff).
		if item.ParentItemID == sourceID &&
			(item.Kind == ItemDiagnostic || strings.HasPrefix(item.ID, "hbizverified_")) {
			sourceChildren++
		}
	}
	return receipts == 1 && sources == 1 && sourceChildren == 1 &&
		verifiedResolvedInteractionSource(source, interaction, invocation) &&
		verifiedHostInteractionResponse(interaction, invocation, receipt) &&
		receipt.Seq > source.Seq
}

// Read the original external response, including its globally indexed siblings.
// A malformed or occupied receipt is a conflict, never permission to re-send.
func (runner *Runner) readInteractionResponse(ctx context.Context, i Interaction, owner Invocation) (bool, error) {
	sourceID := stableID("hinteractionitem", i.ID, string(InteractionResolved))
	receiptID := verifiedInteractionResponseItemID(i.ID)
	source, sourceErr := runner.store.GetItem(ctx, sourceID)
	if sourceErr != nil && !errors.Is(sourceErr, ErrNotFound) {
		return false, sourceErr
	}
	children, err := runner.store.ListItemChildren(ctx, sourceID, ItemChildProofHostAuthority)
	if err != nil {
		return false, err
	}
	receipt, receiptErr := runner.store.GetItem(ctx, receiptID)
	if receiptErr != nil && !errors.Is(receiptErr, ErrNotFound) {
		return false, receiptErr
	}
	if errors.Is(receiptErr, ErrNotFound) {
		if len(children) != 0 {
			return false, ErrConflict
		}
		return false, nil
	}
	if sourceErr != nil || len(children) != 1 || !sameItemIdentity(receipt, children[0]) ||
		receipt.Seq != children[0].Seq || !hasVerifiedInteractionResponse([]Item{source, receipt}, i, owner) {
		return false, ErrConflict
	}
	extra, err := runner.store.ListItemChildren(ctx, receiptID, ItemChildProofAll)
	if err != nil {
		return false, err
	}
	if len(extra) != 0 {
		return false, ErrConflict
	}
	return true, nil
}

func (runner *Runner) requireVerifiedInteractionResponses(ctx context.Context, turnID, invocationID string) error {
	pending, err := runner.resolvedInteractionClaimPending(ctx, turnID, invocationID)
	if err != nil {
		return err
	}
	if pending {
		return ErrInteractionOutcomeUnknown
	}
	return nil
}
