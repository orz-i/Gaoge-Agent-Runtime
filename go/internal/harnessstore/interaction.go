package harnessstore

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"gorm.io/gorm"
)

func (store *Relational) CreateInteraction(
	ctx context.Context,
	value harness.Interaction,
	expectedTurnRevision uint64,
	expectedInvocationRevision uint64,
) (harness.Interaction, bool, error) {
	record, err := interactionToRecord(value)
	if err != nil || expectedTurnRevision == 0 || expectedInvocationRevision == 0 {
		if err == nil {
			err = harness.ErrInvalidRequest
		}
		return harness.Interaction{}, false, err
	}
	var created harness.Interaction
	fresh := false
	err = store.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		created, fresh, err = store.createInteractionTransaction(
			tx, record, value, expectedTurnRevision, expectedInvocationRevision,
		)
		return err
	})
	if err != nil {
		return harness.Interaction{}, false, err
	}
	return created, fresh, nil
}

func (store *Relational) createInteractionTransaction(
	tx *gorm.DB,
	record InteractionRecord,
	value harness.Interaction,
	expectedTurnRevision uint64,
	expectedInvocationRevision uint64,
) (harness.Interaction, bool, error) {
	existing, replayed, err := store.replayInteractionRecord(tx, record.ID, value)
	if err != nil || replayed {
		return existing, false, err
	}
	if err = store.lockInteractionOwners(tx, value, expectedTurnRevision, expectedInvocationRevision); err != nil {
		return harness.Interaction{}, false, err
	}
	if err = ensureNoWaitingInteraction(tx, value.TurnID); err != nil {
		return harness.Interaction{}, false, err
	}
	if err = tx.Create(&record).Error; err != nil {
		return harness.Interaction{}, false, err
	}
	created, err := interactionFromRecord(record)
	return created, err == nil, err
}

func (store *Relational) replayInteractionRecord(
	tx *gorm.DB,
	interactionID string,
	candidate harness.Interaction,
) (harness.Interaction, bool, error) {
	var record InteractionRecord
	err := tx.Clauses(store.rowLock...).Where("id = ?", interactionID).Take(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return harness.Interaction{}, false, nil
	}
	if err != nil {
		return harness.Interaction{}, false, err
	}
	existing, err := interactionFromRecord(record)
	if err != nil {
		return harness.Interaction{}, true, err
	}
	if !sameInteraction(existing, candidate) {
		return harness.Interaction{}, true, harness.ErrConflict
	}
	return existing, true, nil
}

func (store *Relational) lockInteractionOwners(
	tx *gorm.DB,
	value harness.Interaction,
	expectedTurnRevision uint64,
	expectedInvocationRevision uint64,
) error {
	var turn TurnRecord
	err := tx.Clauses(store.rowLock...).
		Where("id = ? AND revision = ? AND status IN ?", value.TurnID, expectedTurnRevision,
			[]string{string(harness.TurnAccepted), string(harness.TurnRunning), string(harness.TurnWaitingInput)}).
		Take(&turn).Error
	if err = interactionOwnerLockError(err); err != nil {
		return err
	}
	var invocation InvocationRecord
	err = tx.Clauses(store.rowLock...).
		Where("id = ? AND turn_id = ? AND revision = ? AND status IN ?", value.InvocationID, value.TurnID, expectedInvocationRevision,
			[]string{string(harness.InvocationAccepted), string(harness.InvocationRunning), string(harness.InvocationWaitingInput)}).
		Take(&invocation).Error
	if err = interactionOwnerLockError(err); err != nil {
		return err
	}
	ownersRunning := turn.Status == string(harness.TurnRunning) &&
		(invocation.Status == string(harness.InvocationAccepted) || invocation.Status == string(harness.InvocationRunning))
	ownersWaiting := turn.Status == string(harness.TurnWaitingInput) && invocation.Status == string(harness.InvocationWaitingInput)
	// A child can reach its first wait before the root's initial segment yields.
	childWaiting := (turn.Status == string(harness.TurnAccepted) || turn.Status == string(harness.TurnRunning)) && invocation.Status == string(harness.InvocationWaitingInput) && invocation.ParentItemID != ""
	if !ownersRunning && !ownersWaiting && !childWaiting {
		return harness.ErrConflict
	}
	return nil
}

func interactionOwnerLockError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return harness.ErrConflict
	}
	return err
}

func ensureNoWaitingInteraction(tx *gorm.DB, turnID string) error {
	var waiting InteractionRecord
	err := tx.Where("turn_id = ? AND status = ?", turnID, string(harness.InteractionWaiting)).Take(&waiting).Error
	if err == nil {
		return harness.ErrConflict
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	return err
}

func (store *Relational) GetInteraction(ctx context.Context, id string) (harness.Interaction, error) {
	var record InteractionRecord
	if err := store.db.WithContext(ctx).Where("id = ?", strings.TrimSpace(id)).Take(&record).Error; err != nil {
		return harness.Interaction{}, mapError(err)
	}
	return interactionFromRecord(record)
}

func (store *Relational) ResolveInteraction(
	ctx context.Context,
	value harness.Interaction,
	expectedRevision uint64,
) (harness.InteractionResolution, error) {
	record, err := interactionToRecord(value)
	if err != nil || expectedRevision == 0 || value.Status != harness.InteractionResolved ||
		len(value.Response) == 0 || !json.Valid(value.Response) {
		if err == nil {
			err = harness.ErrInvalidRequest
		}
		return harness.InteractionResolution{}, err
	}
	var resolution harness.InteractionResolution
	err = store.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		resolution, err = store.resolveInteractionTransaction(tx, value, record, expectedRevision)
		return err
	})
	return resolution, err
}

func (store *Relational) resolveInteractionTransaction(
	tx *gorm.DB,
	value harness.Interaction,
	record InteractionRecord,
	expectedRevision uint64,
) (harness.InteractionResolution, error) {
	turnRow, invocationRow, currentRow, err := store.lockInteractionResolutionState(
		tx, value, expectedRevision,
	)
	if err != nil {
		return harness.InteractionResolution{}, err
	}
	current, err := interactionFromRecord(currentRow)
	if err != nil || current.Status != harness.InteractionWaiting || !sameInteraction(current, value) {
		return harness.InteractionResolution{}, errors.Join(harness.ErrConflict, err)
	}
	if err = persistInteractionResolution(tx, record, currentRow); err != nil {
		return harness.InteractionResolution{}, err
	}
	value.Revision = expectedRevision + 1
	invocation, err := InvocationFromRecord(invocationRow)
	if err != nil {
		return harness.InteractionResolution{}, err
	}
	turn := TurnFromRecord(turnRow)
	return harness.InteractionResolution{Interaction: value, Invocation: invocation, Turn: turn}, nil
}

func (store *Relational) lockInteractionResolutionState(
	tx *gorm.DB,
	value harness.Interaction,
	expectedRevision uint64,
) (TurnRecord, InvocationRecord, InteractionRecord, error) {
	var turn TurnRecord
	err := tx.Clauses(store.rowLock...).
		Where("id = ? AND status = ?", value.TurnID, string(harness.TurnWaitingInput)).Take(&turn).Error
	if err = interactionOwnerLockError(err); err != nil {
		return TurnRecord{}, InvocationRecord{}, InteractionRecord{}, err
	}
	var invocation InvocationRecord
	err = tx.Clauses(store.rowLock...).
		Where("id = ? AND turn_id = ? AND status = ?", value.InvocationID, value.TurnID, string(harness.InvocationWaitingInput)).
		Take(&invocation).Error
	if err = interactionOwnerLockError(err); err != nil {
		return TurnRecord{}, InvocationRecord{}, InteractionRecord{}, err
	}
	var interaction InteractionRecord
	err = tx.Clauses(store.rowLock...).
		Where("id = ? AND revision = ? AND turn_id = ? AND invocation_id = ? AND status = ?",
			value.ID, expectedRevision, value.TurnID, value.InvocationID, string(harness.InteractionWaiting)).
		Take(&interaction).Error
	if err = interactionOwnerLockError(err); err != nil {
		return TurnRecord{}, InvocationRecord{}, InteractionRecord{}, err
	}
	return turn, invocation, interaction, nil
}

func persistInteractionResolution(
	tx *gorm.DB,
	resolved InteractionRecord,
	current InteractionRecord,
) error {
	interactionUpdate := tx.Model(&InteractionRecord{}).
		Where("id = ? AND revision = ? AND status = ?", current.ID, current.Revision, string(harness.InteractionWaiting)).
		Updates(map[string]any{
			"status": resolved.Status, "response_json": resolved.ResponseJSON,
			"revision": current.Revision + 1, "updated_at": resolved.UpdatedAt,
		})
	return singleInteractionResolutionUpdate(interactionUpdate)
}

func singleInteractionResolutionUpdate(result *gorm.DB) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return harness.ErrConflict
	}
	return nil
}

func (store *Relational) ListInteractions(ctx context.Context, turnID string) ([]harness.Interaction, error) {
	return listTurnRecords(ctx, store.db, turnID, interactionFromRecord)
}

func sameInteraction(left, right harness.Interaction) bool {
	return left.ID == right.ID && left.TurnID == right.TurnID && left.InvocationID == right.InvocationID &&
		left.ParentItemID == right.ParentItemID && left.Key == right.Key && left.Kind == right.Kind &&
		reflect.DeepEqual(left.ApplicationRef, right.ApplicationRef) && reflect.DeepEqual(left.ArtifactRefs, right.ArtifactRefs) &&
		string(left.Schema) == string(right.Schema) && string(left.Presentation) == string(right.Presentation)
}

func interactionToRecord(value harness.Interaction) (InteractionRecord, error) {
	if value.ID == "" || value.TurnID == "" || value.InvocationID == "" || value.Key == "" ||
		len(value.Schema) == 0 || !json.Valid(value.Schema) || value.Revision == 0 {
		return InteractionRecord{}, harness.ErrInvalidRequest
	}
	applicationRefJSON := ""
	if value.ApplicationRef != nil {
		raw, err := json.Marshal(value.ApplicationRef)
		if err != nil {
			return InteractionRecord{}, err
		}
		applicationRefJSON = string(raw)
	}
	artifactRefsJSON, err := json.Marshal(value.ArtifactRefs)
	if err != nil {
		return InteractionRecord{}, err
	}
	return InteractionRecord{
		ID: value.ID, TurnID: value.TurnID, InvocationID: value.InvocationID, ParentItemID: value.ParentItemID,
		ApplicationRefJSON: applicationRefJSON, ArtifactRefsJSON: string(artifactRefsJSON),
		Key: value.Key, Kind: string(value.Kind), SchemaJSON: string(value.Schema),
		PresentationJSON: string(value.Presentation), Status: string(value.Status), ResponseJSON: string(value.Response),
		Revision: value.Revision, CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt,
	}, nil
}

func interactionFromRecord(value InteractionRecord) (harness.Interaction, error) {
	if !json.Valid([]byte(value.SchemaJSON)) || value.PresentationJSON != "" && !json.Valid([]byte(value.PresentationJSON)) ||
		value.ResponseJSON != "" && !json.Valid([]byte(value.ResponseJSON)) ||
		value.ApplicationRefJSON != "" && !json.Valid([]byte(value.ApplicationRefJSON)) || !json.Valid([]byte(value.ArtifactRefsJSON)) {
		return harness.Interaction{}, harness.ErrConflict
	}
	var applicationRef *harness.HostRef
	if value.ApplicationRefJSON != "" {
		var ref harness.HostRef
		if err := json.Unmarshal([]byte(value.ApplicationRefJSON), &ref); err != nil {
			return harness.Interaction{}, harness.ErrConflict
		}
		applicationRef = &ref
	}
	artifactRefs := []harness.HostRef{}
	if err := json.Unmarshal([]byte(value.ArtifactRefsJSON), &artifactRefs); err != nil {
		return harness.Interaction{}, harness.ErrConflict
	}
	return harness.Interaction{
		ID: value.ID, TurnID: value.TurnID, InvocationID: value.InvocationID, ParentItemID: value.ParentItemID,
		ApplicationRef: applicationRef, ArtifactRefs: artifactRefs,
		Key: value.Key, Kind: harness.InteractionKind(value.Kind), Schema: json.RawMessage(value.SchemaJSON),
		Presentation: json.RawMessage(value.PresentationJSON), Status: harness.InteractionStatus(value.Status),
		Response: json.RawMessage(value.ResponseJSON), Revision: value.Revision,
		CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt,
	}, nil
}
