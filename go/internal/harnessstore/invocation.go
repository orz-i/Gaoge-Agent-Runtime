package harnessstore

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"gorm.io/gorm"
)

func sameInvocation(left, right harness.Invocation) bool {
	return left.ID == right.ID && left.TurnID == right.TurnID && left.ParentItemID == right.ParentItemID &&
		string(left.Input) == string(right.Input) &&
		left.InputHash == right.InputHash && left.Attempt == right.Attempt
}

func InvocationToRecord(value harness.Invocation) (InvocationRecord, error) {
	if !harness.ValidAgentInvocationForStore(value) {
		return InvocationRecord{}, harness.ErrInvalidRequest
	}
	outputRefs, err := json.Marshal(value.OutputRefs)
	if err != nil {
		return InvocationRecord{}, err
	}
	return InvocationRecord{
		ID: value.ID, TurnID: value.TurnID, ParentItemID: value.ParentItemID,
		InputJSON: string(value.Input), InputHash: value.InputHash, ExecutionRefID: value.ExecutionRefID,
		Status: string(value.Status), Attempt: value.Attempt, OutputRefsJSON: string(outputRefs),
		ErrorCode: value.ErrorCode, ErrorDetail: value.ErrorDetail, Revision: value.Revision,
		CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt,
	}, nil
}

func InvocationFromRecord(value InvocationRecord) (harness.Invocation, error) {
	var outputRefs []harness.HostRef
	if err := json.Unmarshal([]byte(value.OutputRefsJSON), &outputRefs); err != nil {
		return harness.Invocation{}, harness.ErrConflict
	}
	return harness.Invocation{
		ID: value.ID, TurnID: value.TurnID, ParentItemID: value.ParentItemID,
		Input: json.RawMessage(value.InputJSON), InputHash: value.InputHash,
		ExecutionRefID: value.ExecutionRefID, Status: harness.InvocationStatus(value.Status), Attempt: value.Attempt,
		OutputRefs: outputRefs, ErrorCode: value.ErrorCode, ErrorDetail: value.ErrorDetail, Revision: value.Revision,
		CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt,
	}, nil
}

func (store *Relational) CreateInvocation(ctx context.Context, value harness.Invocation) (harness.Invocation, bool, error) {
	value.ParentItemID = strings.TrimSpace(value.ParentItemID)
	record, err := InvocationToRecord(value)
	if err != nil {
		return harness.Invocation{}, false, err
	}
	var saved harness.Invocation
	fresh := false
	err = store.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if lockErr := store.lockAdmissionTurn(tx, value.TurnID); lockErr != nil {
			return lockErr
		}
		var existing InvocationRecord
		loadErr := tx.Where("id = ?", value.ID).Take(&existing).Error
		if loadErr == nil {
			loaded, convertErr := InvocationFromRecord(existing)
			if convertErr != nil {
				return convertErr
			}
			if !sameInvocation(loaded, value) {
				return harness.ErrConflict
			}
			saved = loaded
			return nil
		}
		if !errors.Is(loadErr, gorm.ErrRecordNotFound) {
			return loadErr
		}
		// A standalone Invocation may precede its Turn. The unique insert and
		// any replay still share the same transaction as the admission check.
		saved, fresh, err = createOrReplay(ctx, tx, &record, value,
			func() (harness.Invocation, error) { return New(tx, store.rowLock...).GetInvocation(ctx, value.ID) }, sameInvocation)
		return err
	})
	if err != nil {
		return harness.Invocation{}, false, err
	}
	return saved, fresh, nil
}

func (store *Relational) GetInvocation(ctx context.Context, id string) (harness.Invocation, error) {
	var record InvocationRecord
	if err := store.db.WithContext(ctx).Where("id = ?", strings.TrimSpace(id)).Take(&record).Error; err != nil {
		return harness.Invocation{}, mapError(err)
	}
	return InvocationFromRecord(record)
}

func (store *Relational) GetInvocationByExecutionRefID(ctx context.Context, executionRefID string) (harness.Invocation, error) {
	executionRefID = strings.TrimSpace(executionRefID)
	if executionRefID == "" {
		return harness.Invocation{}, harness.ErrInvalidRequest
	}
	var record InvocationRecord
	if err := store.db.WithContext(ctx).Where("execution_ref_id = ?", executionRefID).Take(&record).Error; err != nil {
		return harness.Invocation{}, mapError(err)
	}
	return InvocationFromRecord(record)
}

func (store *Relational) UpdateInvocation(ctx context.Context, value harness.Invocation, expectedRevision uint64) (harness.Invocation, error) {
	if strings.TrimSpace(value.ID) == "" || expectedRevision == 0 {
		return harness.Invocation{}, harness.ErrInvalidRequest
	}
	record, err := InvocationToRecord(value)
	if err != nil {
		return harness.Invocation{}, err
	}
	record.Revision = expectedRevision + 1
	err = store.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if value.Status == harness.InvocationFailed || value.Status == harness.InvocationCompleted || value.Status == harness.InvocationCancelled {
			if err := store.lockAdmissionTurn(tx, value.TurnID); err != nil {
				return err
			}
			var existing InvocationRecord
			if err := tx.Where("id = ?", value.ID).Take(&existing).Error; err != nil {
				return interactionOwnerLockError(err)
			}
			if existing.Status != string(value.Status) {
				original, err := InvocationFromRecord(existing)
				if err != nil {
					return err
				}
				if !harness.ValidInvocationTerminalTransition(ctx, original, value) {
					return harness.ErrConflict
				}

			}
		}
		result := tx.Model(&InvocationRecord{}).
			Where("id = ? AND revision = ? AND turn_id = ? AND parent_item_id = ? AND input_json = ? AND input_hash = ? AND attempt = ? AND execution_ref_id = ?",
				value.ID, expectedRevision, value.TurnID, value.ParentItemID,
				record.InputJSON, value.InputHash, value.Attempt, value.ExecutionRefID).
			// Enforce terminal immutability in the SAME atomic CAS as the state
			// update, including across independent SQL connections. Explicit
			// RetryInvocation is the only operation that rotates the Attempt.
			Where("(status NOT IN ? OR status = ?)",
				[]string{string(harness.InvocationCompleted), string(harness.InvocationFailed), string(harness.InvocationCancelled)},
				string(value.Status)).
			Updates(map[string]any{
				"status": record.Status, "output_refs_json": record.OutputRefsJSON,
				"error_code": record.ErrorCode, "error_detail": record.ErrorDetail,
				"revision": record.Revision, "updated_at": record.UpdatedAt,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return harness.ErrConflict
		}
		return nil
	})
	if err != nil {
		return harness.Invocation{}, err
	}
	value.Revision = record.Revision
	return value, nil
}

func (store *Relational) RetryInvocation(
	ctx context.Context,
	invocationID string,
	expectedRevision uint64,
	nextExecutionRefID string,
	now time.Time,
) (harness.Invocation, error) {
	invocationID = strings.TrimSpace(invocationID)
	nextExecutionRefID = strings.TrimSpace(nextExecutionRefID)
	if invalidInvocationRetryRequest(invocationID, expectedRevision, nextExecutionRefID, now) {
		return harness.Invocation{}, harness.ErrInvalidRequest
	}
	current, err := store.GetInvocation(ctx, invocationID)
	if err != nil {
		return harness.Invocation{}, err
	}
	if !validStoredInvocationRetry(current, expectedRevision) {
		return harness.Invocation{}, harness.ErrConflict
	}
	err = store.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if lockErr := store.lockAdmissionTurn(tx, current.TurnID); lockErr != nil {
			return lockErr
		}
		if !harness.VerifiedInvocationTerminalWitness(ctx, current, current.Status) {
			return harness.ErrConflict
		}
		if strings.TrimSpace(current.ParentItemID) == "" {
			result := tx.Model(&TurnRecord{}).
				Where("id = ? AND status IN ?", current.TurnID,
					[]string{string(harness.TurnFailed), string(harness.TurnCancelled)}).
				Updates(map[string]any{
					"status": string(harness.TurnRunning), "error_code": "", "error_detail": "",
					"revision": gorm.Expr("revision + ?", 1), "updated_at": now.UTC(),
				})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return harness.ErrConflict
			}
		}
		if err := rotateInvocationAttempt(tx, current, expectedRevision, nextExecutionRefID, now); err != nil {
			return err
		}
		transition, err := harness.RootRetryTransitionFact(current, nextExecutionRefID, now)
		if err != nil {
			return err
		}
		transition.Seq, err = nextItemSeq(tx, current.TurnID)
		if err != nil {
			return err
		}
		record, err := itemToRecord(transition)
		if err != nil {
			return err
		}
		// No public Append admission: this fact is minted ONLY with the
		// original Attempt rotation in this transaction, not budget settlement.
		return mapError(tx.Create(&record).Error)
	})
	if err != nil {
		return harness.Invocation{}, err
	}
	return store.GetInvocation(ctx, current.ID)
}

func invalidInvocationRetryRequest(
	invocationID string,
	expectedRevision uint64,
	nextExecutionRefID string,
	now time.Time,
) bool {
	return invocationID == "" || expectedRevision == 0 || nextExecutionRefID == "" || now.IsZero()
}

func validStoredInvocationRetry(current harness.Invocation, expectedRevision uint64) bool {
	return harness.ValidAgentInvocationForStore(current) && current.ParentItemID == "" &&
		current.Revision == expectedRevision && retryableInvocationStatus(current.Status) && len(current.Input) > 0
}

func rotateInvocationAttempt(
	db *gorm.DB,
	current harness.Invocation,
	expectedRevision uint64,
	nextExecutionRefID string,
	now time.Time,
) error {
	result := db.Model(&InvocationRecord{}).
		Where("id = ? AND revision = ? AND attempt = ? AND execution_ref_id = ? AND status IN ?",
			current.ID, expectedRevision, current.Attempt, current.ExecutionRefID,
			[]string{string(harness.InvocationFailed), string(harness.InvocationCancelled)}).
		Updates(map[string]any{
			"execution_ref_id": nextExecutionRefID, "status": string(harness.InvocationAccepted),
			"attempt": current.Attempt + 1, "output_refs_json": "[]", "error_code": "", "error_detail": "",
			"revision": expectedRevision + 1, "updated_at": now.UTC(),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return harness.ErrConflict
	}
	return nil
}

func retryableInvocationStatus(status harness.InvocationStatus) bool {
	return status == harness.InvocationFailed || status == harness.InvocationCancelled
}

func (store *Relational) ListInvocations(ctx context.Context, turnID string) ([]harness.Invocation, error) {
	return listTurnRecords(ctx, store.db, turnID, InvocationFromRecord)
}
