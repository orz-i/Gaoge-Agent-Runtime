package harnessstore

import (
	"context"
	"encoding/json"
	"strings"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"gorm.io/gorm"
)

func (store *Relational) CreateSession(ctx context.Context, value harness.Session) (harness.Session, bool, error) {
	record := sessionToRecord(value)
	if record.ID == "" {
		return harness.Session{}, false, harness.ErrInvalidRequest
	}
	return createOrReplay(ctx, store.db, &record, value,
		func() (harness.Session, error) { return store.GetSession(ctx, value.ID) }, sameSession)
}

func (store *Relational) GetSession(ctx context.Context, id string) (harness.Session, error) {
	var record SessionRecord
	if err := store.db.WithContext(ctx).Where("id = ?", strings.TrimSpace(id)).Take(&record).Error; err != nil {
		return harness.Session{}, mapError(err)
	}
	return sessionFromRecord(record), nil
}

func (store *Relational) CreateTurn(ctx context.Context, value harness.Turn) (harness.Turn, bool, error) {
	record := turnToRecord(value)
	if record.ID == "" {
		return harness.Turn{}, false, harness.ErrInvalidRequest
	}
	return createOrReplay(ctx, store.db, &record, value,
		func() (harness.Turn, error) { return store.GetTurn(ctx, value.ID) }, sameTurn)
}

func (store *Relational) GetTurn(ctx context.Context, id string) (harness.Turn, error) {
	var record TurnRecord
	if err := store.db.WithContext(ctx).Where("id = ?", strings.TrimSpace(id)).Take(&record).Error; err != nil {
		return harness.Turn{}, mapError(err)
	}
	return TurnFromRecord(record), nil
}

func (store *Relational) UpdateTurn(ctx context.Context, value harness.Turn, expectedRevision uint64) (harness.Turn, error) {
	if strings.TrimSpace(value.ID) == "" || expectedRevision == 0 {
		return harness.Turn{}, harness.ErrInvalidRequest
	}
	record := turnToRecord(value)
	record.Revision = expectedRevision + 1
	update := func(db *gorm.DB) error {
		result := db.Model(&TurnRecord{}).
			Where("id = ? AND revision = ? AND session_id = ? AND host_turn_kind = ? AND host_turn_id = ? AND config_snapshot_id = ?",
				value.ID, expectedRevision, value.SessionID, value.HostTurn.Kind, value.HostTurn.ID, value.ConfigSnapshotID).
			Where("(status NOT IN ? OR status = ?)",
				[]string{string(harness.TurnCompleted), string(harness.TurnFailed), string(harness.TurnCancelled)},
				string(value.Status)).
			Updates(map[string]any{
				"context_checkpoint_id": record.ContextCheckpointID, "context_ref_id": record.ContextRefID,
				"context_generation": record.ContextGeneration, "context_revision": record.ContextRevision,
				"context_lineage_hash":              record.ContextLineageHash,
				"context_covered_through_source_id": record.ContextCoveredThroughSourceID,
				"context_content_hash":              record.ContextContentHash,
				"status":                            record.Status, "revision": record.Revision, "error_code": record.ErrorCode,
				"error_detail": record.ErrorDetail, "updated_at": record.UpdatedAt,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return harness.ErrConflict
		}
		return nil
	}
	var err error
	if value.Status == harness.TurnCompleted || value.Status == harness.TurnFailed ||
		value.Status == harness.TurnCancelled {
		// The terminal status CAS and the original Host continuation claim
		// share one Turn row lock. A read-only Refresh cannot terminalize
		// an unconfirmed physical continuation between proof and COMMIT.
		err = store.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if lockErr := store.lockAdmissionTurn(tx, value.ID); lockErr != nil {
				return lockErr
			}
			var current TurnRecord
			if loadErr := tx.Where("id = ?", value.ID).Take(&current).Error; loadErr != nil {
				return interactionOwnerLockError(loadErr)
			}
			if current.Status != string(value.Status) {
				// The Turn's root Invocation must already carry the
				// exact native terminal result and this caller must
				// hold the original unforgeable operation witness.
				var rootRecord InvocationRecord
				if rootErr := tx.Where("turn_id = ? AND parent_item_id = ?", value.ID, "").
					Take(&rootRecord).Error; rootErr != nil {
					return interactionOwnerLockError(rootErr)
				}
				root, rootErr := InvocationFromRecord(rootRecord)
				if rootErr != nil {
					return rootErr
				}
				if !harness.ValidTurnTerminalTransition(ctx, TurnFromRecord(current), value, root) {
					return harness.ErrConflict
				}

			}
			return update(tx)
		})
	} else {
		err = update(store.db.WithContext(ctx))
	}
	if err != nil {
		return harness.Turn{}, err
	}
	value.Revision = record.Revision
	return value, nil
}
func (store *Relational) PutConfigSnapshot(ctx context.Context, value harness.ConfigSnapshot) (harness.ConfigSnapshot, bool, error) {
	record, err := configToRecord(value)
	if err != nil {
		return harness.ConfigSnapshot{}, false, err
	}
	return createOrReplay(ctx, store.db, &record, value,
		func() (harness.ConfigSnapshot, error) { return store.GetConfigSnapshot(ctx, value.ID) },
		func(left, right harness.ConfigSnapshot) bool {
			return left.TurnID == right.TurnID && left.ContentHash == right.ContentHash
		})
}

func (store *Relational) GetConfigSnapshot(ctx context.Context, id string) (harness.ConfigSnapshot, error) {
	var record ConfigRecord
	if err := store.db.WithContext(ctx).Where("id = ?", strings.TrimSpace(id)).Take(&record).Error; err != nil {
		return harness.ConfigSnapshot{}, mapError(err)
	}
	var value harness.ConfigSnapshot
	if err := json.Unmarshal([]byte(record.PayloadJSON), &value); err != nil {
		return harness.ConfigSnapshot{}, harness.ErrConflict
	}
	return value, nil
}

func sessionToRecord(value harness.Session) SessionRecord {
	return SessionRecord{
		ID: value.ID, HostThreadKind: value.HostThread.Kind, HostThreadID: value.HostThread.ID,
		TenantID: value.Actor.TenantID, ActorID: value.Actor.ActorID, Revision: value.Revision,
		CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt,
	}
}

func sessionFromRecord(value SessionRecord) harness.Session {
	return harness.Session{
		ID: value.ID, HostThread: harness.HostRef{Kind: value.HostThreadKind, ID: value.HostThreadID},
		Actor: kernel.ActorRef{TenantID: value.TenantID, ActorID: value.ActorID}, Revision: value.Revision,
		CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt,
	}
}

func turnToRecord(value harness.Turn) TurnRecord {
	return TurnRecord{
		ID: value.ID, SessionID: value.SessionID, HostTurnKind: value.HostTurn.Kind, HostTurnID: value.HostTurn.ID,
		ConfigSnapshotID: value.ConfigSnapshotID, ContextCheckpointID: value.ContextCheckpointID,
		ContextRefID: value.ContextRef.ID, ContextGeneration: value.ContextRef.Generation, ContextRevision: value.ContextRef.Revision,
		ContextLineageHash: value.ContextRef.LineageHash, ContextCoveredThroughSourceID: value.ContextRef.CoveredThroughSourceID,
		ContextContentHash: value.ContextRef.ContentHash,
		Status:             string(value.Status), Revision: value.Revision, ErrorCode: value.ErrorCode, ErrorDetail: value.ErrorDetail,
		CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt,
	}
}

func TurnFromRecord(value TurnRecord) harness.Turn {
	return harness.Turn{
		ID: value.ID, SessionID: value.SessionID, HostTurn: harness.HostRef{Kind: value.HostTurnKind, ID: value.HostTurnID},
		ConfigSnapshotID: value.ConfigSnapshotID, ContextCheckpointID: value.ContextCheckpointID,
		ContextRef: harness.ContextCheckpointRef{
			ID: value.ContextRefID, Generation: value.ContextGeneration, Revision: value.ContextRevision,
			LineageHash: value.ContextLineageHash, CoveredThroughSourceID: value.ContextCoveredThroughSourceID,
			ContentHash: value.ContextContentHash,
		},
		Status: harness.TurnStatus(value.Status), Revision: value.Revision, ErrorCode: value.ErrorCode, ErrorDetail: value.ErrorDetail,
		CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt,
	}
}

func configToRecord(value harness.ConfigSnapshot) (ConfigRecord, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return ConfigRecord{}, err
	}
	if value.ID == "" || value.TurnID == "" || value.ContentHash == "" {
		return ConfigRecord{}, harness.ErrInvalidRequest
	}
	return ConfigRecord{ID: value.ID, TurnID: value.TurnID, ContentHash: value.ContentHash, PayloadJSON: string(raw), CreatedAt: value.CreatedAt}, nil
}

func sameSession(left, right harness.Session) bool {
	return left.ID == right.ID && left.HostThread == right.HostThread && left.Actor == right.Actor
}

func sameTurn(left, right harness.Turn) bool {
	return left.ID == right.ID && left.SessionID == right.SessionID && left.HostTurn == right.HostTurn && left.ConfigSnapshotID == right.ConfigSnapshotID
}
