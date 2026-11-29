package harness

import (
	"encoding/json"
	"strings"
)

// InteractionAuthorityFactID identifies only the original Host
// Interaction and business-response receipt identities. A recognized but malformed Item
// returns an empty ID with recognized=true so Store admission must reject it.
// Merely using a reserved prefix or parent is never authorization.
func InteractionAuthorityFactID(value Item) (interactionID string, recognized bool) {
	// Retired native continuation claims are not legal new Items.
	if strings.HasPrefix(value.ID, "hcontclaim_") || strings.HasPrefix(value.ID, "hcontdone_") ||
		strings.HasPrefix(value.ParentItemID, "hbizverified_") || strings.HasPrefix(value.ParentItemID, "hcontclaim_") {
		return "", true
	}
	if !strings.HasPrefix(value.ID, "hinteractionitem_") &&
		!strings.HasPrefix(value.ID, "hbizverified_") &&
		(value.Kind != ItemDiagnostic || !strings.HasPrefix(value.ParentItemID, "hinteractionitem_")) {
		return "", false
	}
	var payload struct {
		InteractionID string `json:"interactionID"`
	}
	if err := json.Unmarshal(value.Payload, &payload); err != nil {
		return "", true
	}
	return strings.TrimSpace(payload.InteractionID), true
}

// VerifiedInteractionAuthorityAppend is the single type-specific immutable
// Item proof checked by both reference Memory and SQL Stores BEFORE their
// authoritative AppendItem commit. Recovered callers use the matching
// read-only predicates on precisely the same original persisted facts.
// A custom Store must implement the same atomic admission contract.
func VerifiedInteractionAuthorityAppend(
	value Item, interaction Interaction, invocation Invocation, prior []Item,
) bool {
	id, recognized := InteractionAuthorityFactID(value)
	if !recognized || id == "" || id != interaction.ID ||
		value.TurnID != interaction.TurnID ||
		interaction.InvocationID != invocation.ID || invocation.TurnID != interaction.TurnID ||
		invocation.ExecutionRefID == "" || value.Seq == 0 {
		return false
	}
	candidate := make([]Item, 0, len(prior)+1)
	candidate = append(candidate, prior...)
	candidate = append(candidate, value)
	switch {
	case strings.HasPrefix(value.ID, "hinteractionitem_"):
		return verifiedInteractionSource(value, interaction, invocation)
	case strings.HasPrefix(value.ID, "hbizverified_"):
		return interaction.Status == InteractionResolved &&
			hasVerifiedInteractionResponse(candidate, interaction, invocation)
	default:
		// A competing Item with a reserved parent but foreign ID is an
		// ambiguous receipt, never a legitimate new authority fact.
		return false
	}
}
