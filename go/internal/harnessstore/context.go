package harnessstore

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	runtimecontext "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/context"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (store *Relational) PutContextCheckpoint(
	ctx context.Context,
	value runtimecontext.Checkpoint,
) (runtimecontext.Checkpoint, bool, error) {
	if !runtimecontext.ValidCheckpoint(value) {
		return runtimecontext.Checkpoint{}, false, harness.ErrInvalidRequest
	}
	created := false
	err := store.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var putErr error
		created, putErr = putContextCheckpointTx(tx, value)
		return putErr
	})
	if err != nil {
		return runtimecontext.Checkpoint{}, false, err
	}
	return runtimecontext.CloneCheckpoint(value), created, nil
}

func putContextCheckpointTx(tx *gorm.DB, value runtimecontext.Checkpoint) (bool, error) {
	if tx == nil || !runtimecontext.ValidCheckpoint(value) {
		return false, harness.ErrInvalidRequest
	}
	if err := validateContextCheckpointReferencesTx(tx, value); err != nil {
		return false, err
	}
	record, err := contextCheckpointToRecord(value)
	if err != nil {
		return false, err
	}
	result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&record)
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected == 1 {
		return true, nil
	}
	return replayContextCheckpointTx(tx, value)
}

func validateContextCheckpointReferencesTx(tx *gorm.DB, value runtimecontext.Checkpoint) error {
	if value.ParentCheckpointID != "" {
		var parent ContextCheckpointRecord
		if err := tx.Where("id = ? AND scope_id = ?", value.ParentCheckpointID, value.ScopeID).Take(&parent).Error; err != nil {
			return harness.ErrConflict
		}
	}
	for _, artifactID := range value.ArtifactIDs {
		var artifact ContextArtifactRecord
		if err := tx.Where("id = ? AND scope_id = ?", artifactID, value.ScopeID).Take(&artifact).Error; err != nil {
			return harness.ErrConflict
		}
	}
	return nil
}

func contextCheckpointToRecord(value runtimecontext.Checkpoint) (ContextCheckpointRecord, error) {
	payload, err := marshalCheckpointStorage(value)
	if err != nil {
		return ContextCheckpointRecord{}, err
	}
	return ContextCheckpointRecord{
		ID: value.ID, ScopeID: value.ScopeID, Generation: value.Generation, Revision: value.Revision,
		StaticFingerprint: value.StaticFingerprint, CoveredThroughSourceID: value.CoveredThroughSourceID,
		CoveredPathHash: value.CoveredPathHash, SourceAligned: runtimecontext.SourceAlignedCheckpoint(value),
		PayloadJSON: payload,
	}, nil
}

func replayContextCheckpointTx(tx *gorm.DB, value runtimecontext.Checkpoint) (bool, error) {
	var existingRecord ContextCheckpointRecord
	if loadErr := tx.Where("id = ?", value.ID).Take(&existingRecord).Error; loadErr != nil {
		return false, harness.ErrConflict
	}
	existing, loadErr := contextCheckpointFromRecord(existingRecord)
	if loadErr != nil || !reflect.DeepEqual(existing, value) {
		return false, harness.ErrConflict
	}
	return false, nil
}

func (store *Relational) GetContextCheckpoint(ctx context.Context, id string) (runtimecontext.Checkpoint, error) {
	var record ContextCheckpointRecord
	if err := store.db.WithContext(ctx).Where("id = ?", strings.TrimSpace(id)).Take(&record).Error; err != nil {
		return runtimecontext.Checkpoint{}, mapError(err)
	}
	return contextCheckpointFromRecord(record)
}

func (store *Relational) GetActiveContextCheckpoint(ctx context.Context, scopeID string) (runtimecontext.Checkpoint, error) {
	scopeID = strings.TrimSpace(scopeID)
	if scopeID == "" {
		return runtimecontext.Checkpoint{}, harness.ErrInvalidRequest
	}
	var head ContextHeadRecord
	if err := store.db.WithContext(ctx).Where("scope_id = ?", scopeID).Take(&head).Error; err != nil {
		return runtimecontext.Checkpoint{}, mapError(err)
	}
	checkpoint, err := store.GetContextCheckpoint(ctx, head.CheckpointID)
	if err != nil || checkpoint.ScopeID != scopeID {
		return runtimecontext.Checkpoint{}, harness.ErrConflict
	}
	return checkpoint, nil
}

func (store *Relational) FindContextCheckpointForPath(
	ctx context.Context,
	query harness.ContextCheckpointPathQuery,
) (runtimecontext.Checkpoint, error) {
	query, err := harness.NormalizeContextCheckpointPathQuery(query)
	if err != nil || store == nil {
		return runtimecontext.Checkpoint{}, harness.ErrInvalidRequest
	}
	pathIndex := newContextCheckpointPathIndex(query.SourcePath)
	for end := len(pathIndex.hashes); end > 0; {
		start := max(end-contextCheckpointPathCandidateChunkSize, 0)
		records, loadErr := store.loadContextCheckpointPathCandidates(ctx, query, pathIndex.hashes[start:end])
		if loadErr != nil {
			return runtimecontext.Checkpoint{}, loadErr
		}
		bestIndex := -1
		best := ContextCheckpointRecord{}
		for _, record := range records {
			index, ok := reusableContextCheckpointCandidate(pathIndex, record, best, bestIndex)
			if !ok || index < start || index >= end {
				continue
			}
			bestIndex = index
			best = record
		}
		if bestIndex >= 0 {
			candidate, loadErr := store.GetContextCheckpoint(ctx, best.ID)
			if loadErr != nil {
				return runtimecontext.Checkpoint{}, loadErr
			}
			if runtimecontext.CheckpointSourceIndex(candidate, query.SourcePath) != bestIndex {
				return runtimecontext.Checkpoint{}, harness.ErrConflict
			}
			return runtimecontext.CloneCheckpoint(candidate), nil
		}
		end = start
	}
	return runtimecontext.Checkpoint{}, harness.ErrNotFound
}

const contextCheckpointPathCandidateChunkSize = 256

func (store *Relational) loadContextCheckpointPathCandidates(
	ctx context.Context,
	query harness.ContextCheckpointPathQuery,
	pathHashes []string,
) ([]ContextCheckpointRecord, error) {
	if store == nil || query.ScopeID == "" || query.StaticFingerprint == "" || len(pathHashes) == 0 {
		return nil, harness.ErrInvalidRequest
	}
	var records []ContextCheckpointRecord
	if err := store.db.WithContext(ctx).
		Select(
			"id", "scope_id", "generation", "revision", "static_fingerprint",
			"covered_through_source_id", "covered_path_hash", "source_aligned",
		).
		Where(
			"scope_id = ? AND static_fingerprint = ? AND source_aligned = ? AND covered_path_hash IN ?",
			query.ScopeID, query.StaticFingerprint, true, pathHashes,
		).
		Find(&records).Error; err != nil {
		return nil, mapError(err)
	}
	return records, nil
}

type contextCheckpointPathIndex struct {
	positions map[string]int
	hashes    []string
}

func newContextCheckpointPathIndex(sourcePath []string) contextCheckpointPathIndex {
	positions := make(map[string]int, len(sourcePath))
	hashes := make([]string, len(sourcePath))
	current := ""
	for index, sourceID := range sourcePath {
		current = runtimecontext.ExtendLineageHash(current, sourceID)
		positions[sourceID] = index
		hashes[index] = current
	}
	return contextCheckpointPathIndex{positions: positions, hashes: hashes}
}

func reusableContextCheckpointCandidate(
	pathIndex contextCheckpointPathIndex,
	candidate ContextCheckpointRecord,
	best ContextCheckpointRecord,
	bestIndex int,
) (int, bool) {
	index, ok := pathIndex.positions[strings.TrimSpace(candidate.CoveredThroughSourceID)]
	if !ok || index < 0 || index >= len(pathIndex.hashes) || candidate.CoveredPathHash != pathIndex.hashes[index] || index < bestIndex {
		return -1, false
	}
	if index == bestIndex && !newerContextCheckpoint(candidate, best) {
		return -1, false
	}
	return index, true
}

func newerContextCheckpoint(left, right ContextCheckpointRecord) bool {
	if right.ID == "" || left.Generation != right.Generation {
		return right.ID == "" || left.Generation > right.Generation
	}
	if left.Revision != right.Revision {
		return left.Revision > right.Revision
	}
	return left.ID > right.ID
}

func (store *Relational) CommitContextCheckpoint(
	ctx context.Context,
	request harness.ContextCheckpointCommit,
) (harness.Turn, error) {
	request.TurnID = strings.TrimSpace(request.TurnID)
	request.ExpectedTurnCheckpointID = strings.TrimSpace(request.ExpectedTurnCheckpointID)
	request.ExpectedHeadCheckpointID = strings.TrimSpace(request.ExpectedHeadCheckpointID)
	checkpoint := runtimecontext.CloneCheckpoint(request.Checkpoint)
	if request.TurnID == "" || request.ExpectedTurnRevision == 0 || request.UpdatedAt.IsZero() ||
		!runtimecontext.ValidCheckpoint(checkpoint) {
		return harness.Turn{}, harness.ErrInvalidRequest
	}
	var updated harness.Turn
	err := store.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		turn, head, headExists, err := store.loadContextCommitStateTx(tx, request, checkpoint)
		if err != nil {
			return err
		}
		if _, err := putContextCheckpointTx(tx, checkpoint); err != nil {
			return err
		}
		if err = commitContextHeadTx(tx, request, checkpoint, head, headExists); err != nil {
			return err
		}
		updated, err = commitContextTurnTx(tx, request, checkpoint, turn)
		return err
	})
	if err != nil {
		return harness.Turn{}, err
	}
	return updated, nil
}

func (store *Relational) loadContextCommitStateTx(
	tx *gorm.DB,
	request harness.ContextCheckpointCommit,
	checkpoint runtimecontext.Checkpoint,
) (harness.Turn, ContextHeadRecord, bool, error) {
	var turnRow TurnRecord
	if err := tx.Clauses(store.rowLock...).
		Where("id = ?", request.TurnID).Take(&turnRow).Error; err != nil {
		return harness.Turn{}, ContextHeadRecord{}, false, mapError(err)
	}
	turn := TurnFromRecord(turnRow)
	if turn.Revision != request.ExpectedTurnRevision || turn.SessionID != checkpoint.ScopeID ||
		strings.TrimSpace(turn.ContextCheckpointID) != request.ExpectedTurnCheckpointID {
		return harness.Turn{}, ContextHeadRecord{}, false, harness.ErrConflict
	}
	if request.ExpectedTurnCheckpointID != "" &&
		strings.TrimSpace(checkpoint.ParentCheckpointID) != request.ExpectedTurnCheckpointID {
		return harness.Turn{}, ContextHeadRecord{}, false, harness.ErrConflict
	}
	head, exists, err := store.loadContextHeadForCommitTx(tx, checkpoint.ScopeID, request.ExpectedHeadCheckpointID)
	return turn, head, exists, err
}

func (store *Relational) loadContextHeadForCommitTx(tx *gorm.DB, scopeID string, expectedCheckpointID string) (ContextHeadRecord, bool, error) {
	var head ContextHeadRecord
	err := tx.Clauses(store.rowLock...).Where("scope_id = ?", scopeID).Take(&head).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if expectedCheckpointID != "" {
			return ContextHeadRecord{}, false, harness.ErrConflict
		}
		return ContextHeadRecord{}, false, nil
	}
	if err != nil {
		return ContextHeadRecord{}, false, err
	}
	return head, true, nil
}

func commitContextHeadTx(
	tx *gorm.DB,
	request harness.ContextCheckpointCommit,
	checkpoint runtimecontext.Checkpoint,
	head ContextHeadRecord,
	exists bool,
) error {
	if !exists {
		result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&ContextHeadRecord{
			ScopeID: checkpoint.ScopeID, CheckpointID: checkpoint.ID, Revision: 1, UpdatedAt: request.UpdatedAt,
		})
		return result.Error
	}
	if head.CheckpointID != request.ExpectedHeadCheckpointID {
		// Another top-level owner advanced the shared head after this Turn built its
		// Context. Keep this Turn's checkpoint lineage durable but detached; future
		// branch-path lookup can still reuse it without interrupting either owner.
		return nil
	}
	if head.CheckpointID == checkpoint.ID {
		return nil
	}
	result := tx.Model(&ContextHeadRecord{}).
		Where("scope_id = ? AND checkpoint_id = ? AND revision = ?", head.ScopeID, request.ExpectedHeadCheckpointID, head.Revision).
		Updates(map[string]any{
			"checkpoint_id": checkpoint.ID, "revision": head.Revision + 1, "updated_at": request.UpdatedAt,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return harness.ErrConflict
	}
	return nil
}

func commitContextTurnTx(
	tx *gorm.DB,
	request harness.ContextCheckpointCommit,
	checkpoint runtimecontext.Checkpoint,
	turn harness.Turn,
) (harness.Turn, error) {
	turn.ContextCheckpointID = checkpoint.ID
	turn.ContextRef = harness.ContextCheckpointRef{
		ID: checkpoint.ID, Generation: checkpoint.Generation, Revision: checkpoint.Revision,
		LineageHash: checkpoint.LineageHash, CoveredThroughSourceID: checkpoint.CoveredThroughSourceID,
		ContentHash: checkpoint.ContentHash,
	}
	turn.UpdatedAt = request.UpdatedAt
	record := turnToRecord(turn)
	record.Revision = request.ExpectedTurnRevision + 1
	result := tx.Model(&TurnRecord{}).
		Where("id = ? AND revision = ? AND context_checkpoint_id = ?", turn.ID, request.ExpectedTurnRevision, request.ExpectedTurnCheckpointID).
		Updates(map[string]any{
			"context_checkpoint_id": record.ContextCheckpointID, "context_ref_id": record.ContextRefID,
			"context_generation": record.ContextGeneration, "context_revision": record.ContextRevision,
			"context_lineage_hash":              record.ContextLineageHash,
			"context_covered_through_source_id": record.ContextCoveredThroughSourceID,
			"context_content_hash":              record.ContextContentHash,
			"revision":                          record.Revision, "updated_at": record.UpdatedAt,
		})
	if result.Error != nil {
		return harness.Turn{}, result.Error
	}
	if result.RowsAffected != 1 {
		return harness.Turn{}, harness.ErrConflict
	}
	turn.Revision = record.Revision
	return turn, nil
}

func contextCheckpointFromRecord(record ContextCheckpointRecord) (runtimecontext.Checkpoint, error) {
	value, err := unmarshalCheckpointStorage(record.PayloadJSON)
	if err != nil || value.ID != record.ID || value.ScopeID != record.ScopeID || value.Generation != record.Generation ||
		value.Revision != record.Revision || value.StaticFingerprint != record.StaticFingerprint ||
		value.CoveredThroughSourceID != record.CoveredThroughSourceID || value.CoveredPathHash != record.CoveredPathHash ||
		runtimecontext.SourceAlignedCheckpoint(value) != record.SourceAligned || !runtimecontext.ValidCheckpoint(value) {
		return runtimecontext.Checkpoint{}, harness.ErrConflict
	}
	return runtimecontext.CloneCheckpoint(value), nil
}

func (store *Relational) PutContextArtifact(
	ctx context.Context,
	value runtimecontext.Artifact,
) (runtimecontext.Artifact, bool, error) {
	if !runtimecontext.ValidArtifact(value) {
		return runtimecontext.Artifact{}, false, harness.ErrInvalidRequest
	}
	payload, err := json.Marshal(value)
	if err != nil {
		return runtimecontext.Artifact{}, false, err
	}
	record := ContextArtifactRecord{
		ID: value.ID, ScopeID: value.ScopeID, Generation: value.Generation, PayloadJSON: string(payload),
	}
	result := store.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&record)
	if result.Error != nil {
		return runtimecontext.Artifact{}, false, result.Error
	}
	if result.RowsAffected == 1 {
		return runtimecontext.CloneArtifacts([]runtimecontext.Artifact{value})[0], true, nil
	}
	existing, loadErr := store.GetContextArtifact(ctx, value.ID)
	if loadErr != nil || !reflect.DeepEqual(existing, value) {
		return runtimecontext.Artifact{}, false, harness.ErrConflict
	}
	return existing, false, nil
}

func (store *Relational) GetContextArtifact(ctx context.Context, id string) (runtimecontext.Artifact, error) {
	var record ContextArtifactRecord
	if err := store.db.WithContext(ctx).Where("id = ?", strings.TrimSpace(id)).Take(&record).Error; err != nil {
		return runtimecontext.Artifact{}, mapError(err)
	}
	var value runtimecontext.Artifact
	if err := json.Unmarshal([]byte(record.PayloadJSON), &value); err != nil ||
		value.ID != record.ID || value.ScopeID != record.ScopeID || value.Generation != record.Generation ||
		!runtimecontext.ValidArtifact(value) {
		return runtimecontext.Artifact{}, harness.ErrConflict
	}
	return runtimecontext.CloneArtifacts([]runtimecontext.Artifact{value})[0], nil
}
