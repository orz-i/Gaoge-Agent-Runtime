package harnesspostgres

import (
	"errors"
	"strings"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"gorm.io/gorm"
)

// boundedInteractionAuthorityChildrenTx loads up to two *authoritative*
// siblings of one globally unique immutable source ID. All Turns are
// inspected: a historical receipt with a corrupted Turn must not disappear
// merely because a SQL filter assumed the claimed owner was trustworthy.
// The Resolved Interaction source allows ordinary non-Diagnostic Artifacts,
// but no additional Diagnostic or reserved Host response child. Receipt and
// continuation-claim parents allow exactly one child of any Kind.
// The caller holds its Turn's serializing transaction lock; no second proof
// ledger or write path is created.
func boundedInteractionAuthorityChildrenTx(
	tx *gorm.DB, parentID string, resolvedSource bool,
) ([]itemRecord, error) {
	query := tx.Where("parent_item_id = ?", parentID)
	if resolvedSource {
		query = query.Where("(kind = ? OR substr(id, 1, ?) = ?)",
			string(harness.ItemDiagnostic), len("hbizverified_"), "hbizverified_")
	}
	var children []itemRecord
	if err := query.Limit(2).Find(&children).Error; err != nil {
		return nil, err
	}
	return children, nil
}

// Called by AppendItem under the original Turn transaction lock. Reserved
// Host callback and continuation proof facts share the exact type-specific
// read predicate exported by Harness, rather than a SQL-only shortcut.
// This is a cold recovery/effect boundary; the Store fetches original
// immutable Turn Item facts rather than introducing a second proof ledger.
func checkInteractionAuthorityAppendTx(tx *gorm.DB, value harness.Item) error {
	interactionID, reserved := harness.InteractionAuthorityFactID(value)
	if !reserved {
		return nil
	}
	if interactionID == "" {
		return harness.ErrConflict
	}
	var interactionRecordValue interactionRecord
	if err := tx.Where("id = ?", interactionID).Take(&interactionRecordValue).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return harness.ErrConflict
		}
		return err
	}
	interaction, err := interactionFromRecord(interactionRecordValue)
	if err != nil {
		return err
	}
	var ownerRecord invocationRecord
	if err = tx.Where("id = ?", interaction.InvocationID).Take(&ownerRecord).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return harness.ErrConflict
		}
		return err
	}
	owner, err := invocationFromRecord(ownerRecord)
	if err != nil {
		return err
	}
	// The original Waiting/Resolved Interaction Item is the root of this
	// Host proof chain, not a completion that needs prior ancestors. Bind
	// its entire immutable payload to the exact Store Interaction state
	// before allowing the source ID to enter the append-only ledger.
	if strings.HasPrefix(value.ID, "hinteractionitem_") {
		if !harness.VerifiedInteractionAuthorityAppend(value, interaction, owner, nil) {
			return harness.ErrConflict
		}
		return nil
	}
	source, found, err := findItem(tx, value.ParentItemID)
	if err != nil {
		return err
	}
	if !found || source.TurnID != value.TurnID || source.Seq >= value.Seq {
		return harness.ErrConflict
	}
	children, err := boundedInteractionAuthorityChildrenTx(tx, source.ID, true)
	if err != nil {
		return err
	}
	prior := []harness.Item{source}
	extra, err := boundedInteractionAuthorityChildrenTx(tx, value.ID, false)
	if err != nil {
		return err
	}
	if len(extra) != 0 {
		return harness.ErrConflict
	}
	for _, row := range children {
		item, err := itemFromRecord(row)
		if err != nil {
			return err
		}
		prior = append(prior, item)
	}
	if !harness.VerifiedInteractionAuthorityAppend(value, interaction, owner, prior) {
		return harness.ErrConflict
	}
	return nil
}
