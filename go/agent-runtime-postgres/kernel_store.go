package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-postgres/models"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget/sqlledger"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel/statehistory"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// KernelStore persists only the feature-neutral Kernel aggregate.
type KernelStore struct {
	db *gorm.DB
}

func (store *KernelStore) kernelTransitionMissingOrConflict(db *gorm.DB, transitionID string) error {
	var count int64
	if err := db.Model(&models.KernelTransitionOutboxRecord{}).Where("id = ?", transitionID).Count(&count).Error; err != nil {
		return translateKernelError(err)
	}
	if count == 0 {
		return kernel.ErrNotFound
	}
	return kernel.ErrConflict
}

func isKernelUniqueConstraint(err error) bool {
	if err == nil {
		return false
	}
	// PostgreSQL error messages are localized. Never infer a durable
	// idempotency conflict from English human-facing text when SQLSTATE
	// is available. A non-unique SQLSTATE must not be reclassified even
	// if its detail contains words like "duplicate key".
	var postgres *pgconn.PgError
	if errors.As(err, &postgres) {
		return postgres.Code == "23505"
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "unique constraint") ||
		strings.Contains(message, "duplicate key") ||
		strings.Contains(message, "unique failed")
}

func (store *KernelStore) applyKernelMutation(
	db *gorm.DB,
	runID string,
	expectedRevision uint64,
	updatedModel models.KernelRunRecord,
	plan statehistory.Plan,
	mutation kernel.StoreMutation,
	lease *kernel.ExecutionLease,
	control bool,
	ownedRecovery bool,
	ownedApproval bool,
) (kernel.Snapshot, error) {
	// Lock before evaluating the DB-time expiry predicate. An UPDATE can
	// otherwise evaluate it before waiting for an unchanged row's lock and
	// commit after the execution lease expires.
	if lease != nil {
		if _, err := lockKernelRun(db, runID); err != nil {
			return kernel.Snapshot{}, err
		}
	}
	query := db.Model(&models.KernelRunRecord{}).Where("run_id = ? AND revision = ? AND parent_run_id = ? AND budget_scope_id = ? AND logical_parent_run_id = ?", runID, expectedRevision, updatedModel.ParentRunID, updatedModel.BudgetScopeID, updatedModel.LogicalParentRunID)
	if ownedRecovery {
		// Only the opaque, exact-source recovery transaction may reach here.
	} else if control {
		// Guarded controls are independently validated under a row lock by
		// applyWithExecution. Do NOT enforce active execution-lease identity.
	} else if lease == nil {
		query = query.Where("execution_epoch = ?", 0)
	} else {
		expectedStatus := kernel.RunStatusRunning
		if ownedApproval {
			expectedStatus = kernel.RunStatusWaitingInput
		}
		query = query.Where(`status = ? AND execution_epoch = ? AND execution_owner = ? AND
            execution_lease_id = ? AND execution_quarantine_revision = 0`,
			string(expectedStatus), lease.Epoch, lease.OwnerID, lease.LeaseID)
		if db.Name() == "postgres" {
			query = query.Where("execution_expires_at > clock_timestamp()")
		} else {
			// SQLite GORM is only a conformance fixture; the authoritative
			// production PostgreSQL path uses DB clock_timestamp() above.
			query = query.Where("execution_expires_at > ?", time.Now().UTC())
		}
	}
	updates := kernelRunUpdates(updatedModel, len(mutation.Events))
	if control {
		// One CAS revokes the old owner before any new worker can commit.
		// Never reset a claimed Run's epoch to zero.
		updates["execution_epoch"] = gorm.Expr("CASE WHEN execution_epoch > 0 THEN execution_epoch + 1 ELSE 0 END")
		updates["execution_owner"] = ""
		updates["execution_lease_id"] = ""
		updates["execution_expires_at"] = nil
	}
	result := query.Updates(updates)
	if result.Error != nil {
		return kernel.Snapshot{}, translateKernelApplyError(result.Error)
	}
	if result.RowsAffected != 1 {
		if control {
			return kernel.Snapshot{}, kernel.ErrConflict
		}
		return kernel.Snapshot{}, store.executionCommitConflict(db, runID, lease)
	}
	if e := pgAppendHistory(db, runID, plan.Appends); e != nil {
		return kernel.Snapshot{}, e
	}
	var persisted models.KernelRunRecord
	if err := db.Where("run_id = ?", runID).First(&persisted).Error; err != nil {
		return kernel.Snapshot{}, translateKernelError(err)
	}
	firstSeq := persisted.LastEventSeq - int64(len(mutation.Events))
	if err := createKernelEvents(db, runID, firstSeq, mutation.Record.Run.UpdatedAt, mutation.Events); err != nil {
		return kernel.Snapshot{}, err
	}
	if err := createKernelTransition(db, mutation.Record.Run, mutation.Events); err != nil {
		return kernel.Snapshot{}, err
	}
	// The row was read under the successful CAS transaction. Never load again
	// after commit: a different worker may already have advanced the revision.
	return kernelSnapshotFrom(db, persisted)
}

const (
	kernelColumnTenantID     = "tenant_id"
	kernelColumnErrorDetail  = "error_detail"
	kernelColumnLastEventSeq = "last_event_seq"
	kernelColumnStatus       = "status"
	kernelColumnRevision     = "revision"
	kernelColumnErrorCode    = "error_code"
	kernelColumnEndedAt      = "ended_at"
	kernelColumnUpdatedAt    = "updated_at"
)

var (
	errKernelStateJSON          = errors.New("kernel state is invalid JSON")
	errKernelEventJSON          = errors.New("kernel event data is invalid JSON")
	errPersistedKernelStateJSON = errors.New("persisted kernel state is invalid JSON")
	errPersistedKernelEventJSON = errors.New("persisted kernel event data is invalid JSON")
)

var _ kernel.Store = (*KernelStore)(nil)

// NewKernelStore creates the PostgreSQL Kernel adapter without exposing the legacy Store.
func NewKernelStore(db *gorm.DB) *KernelStore {
	return &KernelStore{db: db}
}

// Create atomically persists the initial Run and its Event stream.
func (store *KernelStore) Create(
	ctx context.Context,
	record kernel.Record,
	events []kernel.EventDraft,
) (kernel.Snapshot, error) {
	if store == nil || store.db == nil || record.Run.ID == "" {
		return kernel.Snapshot{}, kernel.ErrNotFound
	}
	model, err := kernelRunRecordFrom(record, int64(len(events)))
	if err != nil {
		return kernel.Snapshot{}, err
	}
	plan := statehistory.Prepare(string(record.Run.Kind), nil, record.State, statehistory.Manifest{}, record.Run.Revision)
	model.StateJSON = string(plan.Physical())
	if record.ExecutionRequired {
		model.ExecutionEpoch = 1
	}
	var snapshot kernel.Snapshot
	err = store.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if e := pgReserveRunIdentity(tx, record.Run.ID); e != nil {
			return e
		}
		if _, e := pgValidateLiveRunOwners(ctx, tx, record.Run); e != nil {
			return e
		}
		if createErr := tx.Create(&model).Error; createErr != nil {
			return translateKernelError(createErr)
		}
		if e := pgAppendHistory(tx, record.Run.ID, plan.Appends); e != nil {
			return e
		}
		scoped := &KernelStore{db: tx}
		if e := kernel.ValidateCreationRetry(ctx, record.BudgetEnrollment, scoped.Load, scoped.LoadCreationDecision); e != nil {
			return e
		}
		if e := kernel.EnrollRunBudget(ctx, sqlledger.Store{DB: tx.Statement.ConnPool, Lock: tx.Name() == "postgres"}, record); e != nil {
			return e
		}
		if createErr := createKernelEvents(tx, record.Run.ID, 0, record.Run.UpdatedAt, events); createErr != nil {
			return createErr
		}
		if createErr := createKernelTransition(tx, record.Run, events); createErr != nil {
			return createErr
		}
		// Read the actual persisted row within this transaction. PostgreSQL
		// timestamps have microsecond precision, and the in-memory record can
		// contain nanoseconds. A post-commit Load could instead see another
		// worker's subsequent revision.
		var persisted models.KernelRunRecord
		if readErr := tx.Where("run_id = ?", record.Run.ID).First(&persisted).Error; readErr != nil {
			return translateKernelError(readErr)
		}
		var snapshotErr error
		snapshot, snapshotErr = kernelSnapshotFrom(tx, persisted)
		return snapshotErr
	})
	if err != nil {
		return kernel.Snapshot{}, err
	}
	return snapshot, nil
}

// Load returns only the current aggregate Snapshot. Event history is read via
// ListEvents so the hot CAS/recovery path stays independent of journal size.
func (store *KernelStore) Load(ctx context.Context, runID string) (kernel.Snapshot, error) {
	if store == nil || store.db == nil {
		return kernel.Snapshot{}, kernel.ErrNotFound
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return kernel.Snapshot{}, kernel.ErrNotFound
	}
	db := store.db.WithContext(ctx)
	var runRecord models.KernelRunRecord
	if err := db.Where("run_id = ?", runID).First(&runRecord).Error; err != nil {
		return kernel.Snapshot{}, translateKernelError(err)
	}
	return kernelSnapshotFrom(db, runRecord)
}

// ListEvents returns one monotonic journal page without loading aggregate state.
func (store *KernelStore) ListEvents(
	ctx context.Context,
	runID string,
	afterSeq int64,
	limit int,
) ([]kernel.Event, error) {
	if store == nil || store.db == nil || strings.TrimSpace(runID) == "" || afterSeq < 0 || limit <= 0 || limit > 10_000 {
		return nil, kernel.ErrInvalidInput
	}
	runID = strings.TrimSpace(runID)
	var records []models.KernelEventRecord
	err := store.db.WithContext(ctx).Where("run_id = ? AND seq > ?", runID, afterSeq).
		Order("seq ASC").Limit(limit).Find(&records).Error
	if err != nil {
		return nil, translateKernelError(err)
	}
	if len(records) == 0 {
		var count int64
		if err = store.db.WithContext(ctx).Model(&models.KernelRunRecord{}).Where("run_id = ?", runID).Count(&count).Error; err != nil {
			return nil, translateKernelError(err)
		}
		if count == 0 {
			return nil, kernel.ErrNotFound
		}
	}
	return kernelEventsFrom(records)
}

// Commit is the single Run/effect/usage mutation transaction.
func (store *KernelStore) Commit(ctx context.Context, runID string, expectedRevision uint64, mutation kernel.StoreMutation, auth kernel.CommitAuthority) (kernel.Snapshot, bool, error) {
	lease, guard, recovery := auth.Lease, auth.Control, auth.Recovery
	if e := auth.Validate(runID, expectedRevision, mutation); e != nil {
		return kernel.Snapshot{}, false, e
	}
	if lease != nil && !pgExecutionLeaseValid(*lease) {
		return kernel.Snapshot{}, false, kernel.ErrInvalidInput
	}
	revoked := false

	if store == nil || store.db == nil || strings.TrimSpace(runID) == "" {
		return kernel.Snapshot{}, false, kernel.ErrNotFound
	}
	p, managed, err := guard.ManagedCancellation(runID, expectedRevision, mutation)
	if err != nil {
		return kernel.Snapshot{}, false, err
	}
	var updatedModel models.KernelRunRecord
	if !managed {
		updatedModel, err = kernelRunRecordFrom(mutation.Record, 0)
		if err != nil {
			return kernel.Snapshot{}, false, err
		}
	}
	var snapshot kernel.Snapshot
	err = store.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Parent terminal control and already admitted child effects share the
		// authoritative parent row lock. A child Approval control must lock its
		// ancestry first so a concurrent parent Cancel cannot slip past CAS.
		if mutation.Ledger != nil && lease == nil && guard == nil && recovery == nil && (mutation.Record.Run.ParentRunID == "" || !mutation.PhysicalPermit.IsPresent()) {
			return kernel.ErrExecutionRequired
		}
		if (guard != nil && guard.Kind == kernel.ControlApproval) || (guard == nil && recovery == nil && mutation.Ledger != nil) {
			var child models.KernelRunRecord
			if readErr := tx.Where("run_id = ?", runID).First(&child).Error; readErr != nil {
				return translateKernelError(readErr)
			}
			if child.ParentRunID != "" {
				source, e := kernelSnapshotFrom(tx, child)
				if e != nil {
					return e
				}
				if _, lockErr := pgValidateLiveRunOwners(ctx, tx, source.Run); lockErr != nil {
					return lockErr
				}
			}
		}
		// All writes to a root with an admitted physical segment compete
		// under this exact Run row lock. No other writer can advance a
		// revision behind an owned Agent callback, and an authenticated
		// first-party scoped Runtime may still commit its own segment.
		lockedRun, lockErr := lockKernelRun(tx, runID)
		if lockErr != nil {
			return lockErr
		}
		// Native authority is required before evaluating a physical-scope fence.
		// Control and exact leased writes retain their separate authority paths.
		if lease == nil && guard == nil && recovery == nil && lockedRun.ExecutionEpoch > 0 {
			return kernel.ErrExecutionRequired
		}
		current, decodeErr := kernelSnapshotFrom(tx, lockedRun)
		if decodeErr != nil {
			return decodeErr
		}
		var transfer kernel.ManagedTransfer
		if managed {
			var replay bool
			var e error
			transfer, mutation, replay, e = pgManagedControl(ctx, tx, lockedRun, current, p)
			if e != nil {
				return e
			}
			if replay {
				snapshot = current
				return nil
			}
			updatedModel, e = kernelRunRecordFrom(mutation.Record, 0)
			if e != nil {
				return e
			}
		}
		if e := pgNativeEntryGate(tx, runID); e != nil {
			return e
		}
		if recovery != nil {
			g, p := recovery.Grant, recovery.Permit
			row, e := pgLoadOwnedPhysicalGrant(tx, g)
			if errors.Is(e, kernel.ErrNotFound) {
				return kernel.ErrExecutionConflict
			}
			if e != nil {
				return e
			}
			if e = kernel.ValidateOwnedPhysicalRecovery(g, current, pgManagedLease(lockedRun), expectedRevision, mutation, p, pgCallbackCompletion(row), 0); e != nil {
				return e
			}
		}
		accounting := sqlledger.Store{DB: tx.Statement.ConnPool, Lock: tx.Name() == "postgres"}
		ledger, e := kernel.PlanRunBudgetMutation(ctx, accounting, current.Run, mutation, guard != nil)
		if e != nil {
			return e
		}
		if e = accounting.Apply(ctx, runID, ledger); e != nil {
			return e
		}
		var active []models.KernelEffectRecord
		if queryErr := pgActiveEffects(tx).Where(activeEffectScope, runID, runID).Find(&active).Error; queryErr != nil {
			return translateKernelError(queryErr)
		}
		// A native waiting owner cannot bypass approval through ordinary Apply.
		// Preserve Memory's authority precedence before checking the gate.
		if lease != nil && guard == nil && current.Run.Status == kernel.RunStatusWaitingInput {
			for _, row := range active {
				original := pgPhysicalGrant(row)
				if original.ChildRunID == runID && original.IsOwned() && !original.MatchesExecution(*lease) {
					return kernel.ErrExecutionConflict
				}
			}
			if lockedRun.ExecutionQuarantineRevision != 0 {
				return kernel.ErrExecutionQuarantined
			}
			now, clockErr := pgStoreNow(tx)
			if clockErr != nil {
				return clockErr
			}
			if !pgLeaseMatches(lockedRun, *lease, now) {
				return kernel.ErrExecutionConflict
			}
			return kernel.ErrExecutionRequired
		}
		if recovery != nil && len(active) != 1 {
			return kernel.ErrChildExecutionBusy
		}
		var approvalLease *kernel.ExecutionLease
		rootGrantFound := false
		for _, record := range active {
			if record.ChildRunID == runID {
				rootGrantFound = true
				original := pgPhysicalGrant(record)
				if recovery != nil {
					if original != recovery.Grant {
						return kernel.ErrExecutionConflict
					}
					continue
				}
				if original.IsOwned() {
					if guard != nil {
						originalLease, ok := mutation.PhysicalPermit.ExecutionLease()
						now, timeErr := pgStoreNow(tx)
						if timeErr != nil {
							return timeErr
						}
						if guard.Kind != kernel.ControlApproval || !ok || !original.MatchesExecution(originalLease) || !pgLeaseMatches(lockedRun, originalLease, now) {
							return kernel.ErrChildExecutionBusy
						}
						approvalLease = &originalLease
					} else if lease == nil || !original.MatchesExecution(*lease) {
						return kernel.ErrChildExecutionBusy
					}
				}
				if !mutation.PhysicalPermit.Matches(original, current) {
					return kernel.ErrChildExecutionBusy
				}
			} else {
				return kernel.ErrChildExecutionBusy
			}
		}
		if !rootGrantFound && mutation.PhysicalPermit.IsPresent() {
			return kernel.ErrExecutionConflict
		}
		if guard != nil {
			persisted, lockErr := lockKernelRun(tx, runID)
			if lockErr != nil {
				return lockErr
			}
			if persisted.Revision != expectedRevision {
				return kernel.ErrConflict
			}
			current, decodeErr := kernelSnapshotFrom(tx, persisted)
			if decodeErr != nil {
				return decodeErr
			}
			now, timeErr := pgStoreNow(tx)
			if timeErr != nil {
				return timeErr
			}
			if validationErr := kernel.ValidateControl(current, *guard, mutation, now); validationErr != nil {
				return validationErr
			}
			if persisted.ExecutionQuarantineRevision != 0 && mutation.Record.Run.Status == kernel.RunStatusRunning {
				return kernel.ErrExecutionQuarantined
			}
			if persisted.ExecutionEpoch == math.MaxInt64 {
				return kernel.ErrExecutionConflict
			}
			revoked = persisted.ExecutionEpoch > 0 && approvalLease == nil
		}
		var applyErr error
		effectiveLease := lease
		if approvalLease != nil {
			effectiveLease = approvalLease
		}
		managedPoint, managedErr := pgManagedMutation(tx, current, mutation, effectiveLease)
		if managedErr != nil {
			return managedErr
		}
		_, manifest, e := statehistory.OpenPhysical(json.RawMessage(lockedRun.StateJSON))
		if e != nil {
			return e
		}
		plan := statehistory.Prepare(string(mutation.Record.Run.Kind), current.State, mutation.Record.State, manifest, mutation.Record.Run.Revision)
		updatedModel.StateJSON = string(plan.Physical())
		snapshot, applyErr = store.applyKernelMutation(tx, runID, expectedRevision, updatedModel, plan, mutation, effectiveLease, guard != nil && approvalLease == nil, recovery != nil, approvalLease != nil)
		if applyErr != nil {
			return applyErr
		}
		if managed {
			transfer.ResultDigest = kernel.ManagedDigest(snapshot)
			return pgSaveManaged(tx, transfer)
		}
		if managedPoint != nil {
			// PostgreSQL may represent timestamps at a different precision than
			// the Feature proposal. Bind the full actual same-transaction row,
			// including EventHead; do not truncate or weaken source comparison.
			managedPoint.Source = snapshot
			return pgSaveManaged(tx, kernel.ManagedInitialTransfer(*managedPoint))
		}
		return nil
	})
	if err != nil {
		return kernel.Snapshot{}, false, err
	}
	return snapshot, revoked, nil
}

// ClaimTransitions leases committed transitions to one projector. PostgreSQL
// uses row locks with SKIP LOCKED so multiple projector workers can drain the
// same outbox without serializing unrelated rows; SQLite conformance tests use
// the same transaction without the PostgreSQL-only locking clause.
func (store *KernelStore) ClaimTransitions(
	ctx context.Context,
	request kernel.TransitionClaimRequest,
) ([]kernel.TransitionClaim, error) {
	if store == nil || store.db == nil || strings.TrimSpace(request.WorkerID) == "" || request.Limit <= 0 ||
		request.LeaseDuration <= 0 || request.Now.IsZero() {
		return nil, kernel.ErrInvalidInput
	}
	var claims []kernel.TransitionClaim
	err := store.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Quarantine head poison and keep scanning within a fixed transaction
		// budget. A single page may contain only malformed rows, so a healthy
		// different Run must not wait for another projector polling interval.
		// Do not scan unbounded poison within one database transaction.
		const maxScanPages = 4
		claims = make([]kernel.TransitionClaim, 0, min(request.Limit, 128))
		for page := 0; page < maxScanPages && len(claims) < request.Limit; page++ {
			pageSize := min(max(request.Limit-len(claims), 32), 128)
			query := tx.Where("quarantine_code = ? AND available_at <= ? AND (lease_until IS NULL OR lease_until <= ?)",
				"", request.Now.UTC(), request.Now.UTC()).
				Order("available_at ASC, committed_at ASC, id ASC").Limit(pageSize)
			if tx.Name() == "postgres" {
				query = query.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"})
			}
			var records []models.KernelTransitionOutboxRecord
			if err := query.Find(&records).Error; err != nil {
				return translateKernelError(err)
			}
			for _, record := range records {
				if len(claims) >= request.Limit {
					break
				}
				transition, decodeErr := kernelTransitionFrom(record)
				failure := ""
				if decodeErr != nil {
					failure = "invalid_events"
				} else if record.Revision == 0 ||
					record.ID != fmt.Sprintf("%s:%d", record.RunID, record.Revision) ||
					!kernel.NeedsTransitionProjection(kernel.RunStatus(record.Status), transition.Events) {
					failure = "invalid_projection"
				}
				if failure != "" {
					// This row is already locked. Quarantine only delivery metadata
					// in the SAME claim transaction; preserve immutable events.
					result := tx.Model(&models.KernelTransitionOutboxRecord{}).
						Where("id = ? AND quarantine_code = ?", record.ID, "").
						Updates(map[string]interface{}{
							"quarantine_code": failure, "quarantined_at": request.Now.UTC(),
							"lease_id": "", "worker_id": "", "lease_until": nil,
						})
					if result.Error != nil {
						return translateKernelApplyError(result.Error)
					}
					if result.RowsAffected != 1 {
						return kernel.ErrConflict
					}
					continue
				}
				record.Attempts++
				record.WorkerID = strings.TrimSpace(request.WorkerID)
				record.LeaseID = fmt.Sprintf("%s:%s:%d", record.WorkerID, record.ID, record.Attempts)
				leaseUntil := request.Now.UTC().Add(request.LeaseDuration)
				record.LeaseUntil = &leaseUntil
				result := tx.Model(&models.KernelTransitionOutboxRecord{}).
					Where("id = ? AND attempts = ? AND quarantine_code = ?", record.ID, record.Attempts-1, "").
					Updates(map[string]interface{}{
						"attempts": record.Attempts, "worker_id": record.WorkerID,
						"lease_id": record.LeaseID, "lease_until": leaseUntil,
					})
				if result.Error != nil {
					return translateKernelApplyError(result.Error)
				}
				if result.RowsAffected != 1 {
					return kernel.ErrConflict
				}
				transition.Attempts = record.Attempts
				claims = append(claims, kernel.TransitionClaim{
					Transition: transition, LeaseID: record.LeaseID, WorkerID: record.WorkerID, LeaseUntil: leaseUntil,
				})
			}
			if len(records) < pageSize {
				break // This scan exhausted currently eligible work.
			}
		}
		return nil
	})
	return claims, err
}

// AckTransition removes one successfully projected committed transition.
func (store *KernelStore) AckTransition(ctx context.Context, request kernel.TransitionLeaseRequest) error {
	if store == nil || store.db == nil || !validKernelTransitionLease(request) {
		return kernel.ErrInvalidInput
	}
	result := store.db.WithContext(ctx).Where(
		"id = ? AND lease_id = ? AND worker_id = ? AND quarantine_code = ?", request.TransitionID, request.LeaseID, request.WorkerID, "",
	).Delete(&models.KernelTransitionOutboxRecord{})
	if result.Error != nil {
		return translateKernelError(result.Error)
	}
	if result.RowsAffected == 1 {
		return nil
	}
	return store.kernelTransitionMissingOrConflict(store.db.WithContext(ctx), request.TransitionID)
}

// RetryTransition releases a failed projection for later retry.
func (store *KernelStore) RetryTransition(ctx context.Context, request kernel.TransitionRetryRequest) error {
	if store == nil || store.db == nil || !validKernelTransitionLease(request.TransitionLeaseRequest) {
		return kernel.ErrInvalidInput
	}
	result := store.db.WithContext(ctx).Model(&models.KernelTransitionOutboxRecord{}).
		Where("id = ? AND lease_id = ? AND worker_id = ?", request.TransitionID, request.LeaseID, request.WorkerID).
		Updates(map[string]interface{}{
			"available_at": request.AvailableAt.UTC(), "lease_id": "", "worker_id": "", "lease_until": nil,
		})
	if result.Error != nil {
		return translateKernelError(result.Error)
	}
	if result.RowsAffected == 1 {
		return nil
	}
	return store.kernelTransitionMissingOrConflict(store.db.WithContext(ctx), request.TransitionID)
}

func kernelRunRecordFrom(record kernel.Record, lastEventSeq int64) (models.KernelRunRecord, error) {
	checkpointJSON, err := marshalOptional(record.Checkpoint)
	if err != nil {
		return models.KernelRunRecord{}, err
	}
	resultJSON, err := marshalOptional(record.Result)
	if err != nil {
		return models.KernelRunRecord{}, err
	}
	if !json.Valid(record.State) {
		return models.KernelRunRecord{}, errKernelStateJSON
	}
	return models.KernelRunRecord{
		RunID: record.Run.ID, RequestID: record.Run.RequestID, ParentRunID: record.Run.ParentRunID, BudgetScopeID: record.Run.BudgetScopeID, LogicalParentRunID: record.Run.LogicalParentRunID, Kind: string(record.Run.Kind),
		TenantID: record.Run.Actor.TenantID, ActorID: record.Run.Actor.ActorID,
		ThreadKind: record.Run.Thread.Kind, ThreadID: record.Run.Thread.ID,
		Goal: record.Run.Goal, Status: string(record.Run.Status), Revision: record.Run.Revision,
		ErrorCode: record.Run.ErrorCode, ErrorDetail: record.Run.ErrorDetail,
		DeadlineAt: cloneTime(record.Run.DeadlineAt), EndedAt: cloneTime(record.Run.EndedAt),
		StateJSON: string(record.State), CheckpointJSON: checkpointJSON, ResultJSON: resultJSON,
		LastEventSeq: lastEventSeq, CreatedAt: record.Run.CreatedAt.UTC(), UpdatedAt: record.Run.UpdatedAt.UTC(),
	}, nil
}

func kernelRunUpdates(record models.KernelRunRecord, eventCount int) map[string]interface{} {
	return map[string]interface{}{
		"request_id": record.RequestID, "parent_run_id": record.ParentRunID, "kind": record.Kind,
		kernelColumnTenantID: record.TenantID, "actor_id": record.ActorID,
		"thread_kind": record.ThreadKind, "thread_id": record.ThreadID,
		"goal": record.Goal, kernelColumnStatus: record.Status, kernelColumnRevision: record.Revision,
		kernelColumnErrorCode: record.ErrorCode, kernelColumnErrorDetail: record.ErrorDetail,
		"deadline_at": record.DeadlineAt, kernelColumnEndedAt: record.EndedAt,
		"state_json": record.StateJSON, "checkpoint_json": record.CheckpointJSON,
		"result_json":            record.ResultJSON,
		kernelColumnLastEventSeq: gorm.Expr(kernelColumnLastEventSeq+" + ?", eventCount),
		"created_at":             record.CreatedAt, kernelColumnUpdatedAt: record.UpdatedAt,
	}
}

func createKernelEvents(
	db *gorm.DB,
	runID string,
	currentSeq int64,
	createdAt time.Time,
	drafts []kernel.EventDraft,
) error {
	if len(drafts) == 0 {
		return nil
	}
	records := make([]models.KernelEventRecord, 0, len(drafts))
	for index, draft := range drafts {
		data := ""
		if len(draft.Data) > 0 {
			if !json.Valid(draft.Data) {
				return errKernelEventJSON
			}
			data = string(draft.Data)
		}
		records = append(records, models.KernelEventRecord{
			RunID: runID, Seq: currentSeq + int64(index) + 1,
			Type: draft.Type, Message: draft.Message, DataJSON: data, CreatedAt: createdAt.UTC(),
		})
	}
	return translateKernelError(db.Create(&records).Error)
}

func createKernelTransition(db *gorm.DB, run kernel.Run, drafts []kernel.EventDraft) error {
	if !kernel.NeedsTransitionProjection(run.Status, drafts) {
		return nil
	}
	encoded, err := json.Marshal(persistedKernelTransitionEventsFrom(drafts))
	if err != nil {
		return errKernelEventJSON
	}
	record := models.KernelTransitionOutboxRecord{
		ID: fmt.Sprintf("%s:%d", run.ID, run.Revision), RunID: run.ID,
		Kind: string(run.Kind), Status: string(run.Status), Revision: run.Revision,
		EventsJSON: string(encoded), CommittedAt: run.UpdatedAt.UTC(), AvailableAt: run.UpdatedAt.UTC(),
	}
	return translateKernelError(db.Create(&record).Error)
}

func kernelTransitionFrom(record models.KernelTransitionOutboxRecord) (kernel.CommittedTransition, error) {
	var persisted []persistedKernelTransitionEvent
	if err := json.Unmarshal([]byte(record.EventsJSON), &persisted); err != nil {
		return kernel.CommittedTransition{}, errPersistedKernelEventJSON
	}
	return kernel.CommittedTransition{
		ID: record.ID, RunID: record.RunID, Kind: kernel.RunKind(record.Kind),
		Status: kernel.RunStatus(record.Status), Revision: record.Revision,
		Events:      kernelEventDraftsFromPersistedTransitionEvents(persisted),
		CommittedAt: record.CommittedAt.UTC(), Attempts: record.Attempts,
	}, nil
}

// persistedKernelTransitionEvent is deliberately distinct from the public
// Kernel Event journal shape. Wakeup/WakeupAt are transaction projection
// metadata and must survive an outbox restart without leaking into ListEvents.
type persistedKernelTransitionEvent struct {
	Type             string          `json:"type"`
	Message          string          `json:"message,omitempty"`
	Data             json.RawMessage `json:"data,omitempty"`
	Wakeup           bool            `json:"wakeup,omitempty"`
	WakeupAt         *time.Time      `json:"wakeupAt,omitempty"`
	WakeupGeneration uint64          `json:"wakeupGeneration,omitempty"`
}

func persistedKernelTransitionEventsFrom(drafts []kernel.EventDraft) []persistedKernelTransitionEvent {
	result := make([]persistedKernelTransitionEvent, len(drafts))
	for index, draft := range drafts {
		result[index] = persistedKernelTransitionEvent{
			Type: draft.Type, Message: draft.Message, Data: append(json.RawMessage(nil), draft.Data...),
			Wakeup: draft.Wakeup, WakeupAt: cloneTime(draft.WakeupAt), WakeupGeneration: draft.WakeupGeneration,
		}
	}
	return result
}

func kernelEventDraftsFromPersistedTransitionEvents(values []persistedKernelTransitionEvent) []kernel.EventDraft {
	result := make([]kernel.EventDraft, len(values))
	for index, value := range values {
		result[index] = kernel.EventDraft{
			Type: value.Type, Message: value.Message, Data: append(json.RawMessage(nil), value.Data...),
			Wakeup: value.Wakeup, WakeupAt: cloneTime(value.WakeupAt), WakeupGeneration: value.WakeupGeneration,
		}
	}
	return result
}

func validKernelTransitionLease(request kernel.TransitionLeaseRequest) bool {
	return strings.TrimSpace(request.TransitionID) != "" && strings.TrimSpace(request.LeaseID) != "" &&
		strings.TrimSpace(request.WorkerID) != ""
}

func kernelSnapshotFrom(db *gorm.DB, runRecord models.KernelRunRecord) (kernel.Snapshot, error) {
	checkpoint, hasCheckpoint, err := unmarshalCheckpoint(runRecord.CheckpointJSON)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	result, hasResult, err := unmarshalResult(runRecord.ResultJSON)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	state := json.RawMessage(runRecord.StateJSON)
	hot, manifest, e := statehistory.OpenPhysical(state)
	if e != nil {
		return kernel.Snapshot{}, errors.Join(errPersistedKernelStateJSON, e)
	}
	if !manifest.Empty() {
		state, e = statehistory.Restore(hot, manifest, func(stream int, gen uint64, count int) ([]json.RawMessage, error) {
			return pgReadHistory(db, runRecord.RunID, stream, gen, count)
		})
		if e != nil {
			return kernel.Snapshot{}, errors.Join(errPersistedKernelStateJSON, e)
		}
	}

	snapshot := kernel.Snapshot{
		Run: kernel.Run{
			ID: runRecord.RunID, Kind: kernel.RunKind(runRecord.Kind),
			Actor:     kernel.ActorRef{TenantID: runRecord.TenantID, ActorID: runRecord.ActorID},
			Thread:    kernel.ThreadRef{Kind: runRecord.ThreadKind, ID: runRecord.ThreadID},
			RequestID: runRecord.RequestID, ParentRunID: runRecord.ParentRunID, BudgetScopeID: runRecord.BudgetScopeID, LogicalParentRunID: runRecord.LogicalParentRunID, Goal: runRecord.Goal,
			Status: kernel.RunStatus(runRecord.Status), Revision: runRecord.Revision,
			ErrorCode: runRecord.ErrorCode, ErrorDetail: runRecord.ErrorDetail,
			DeadlineAt: cloneTime(runRecord.DeadlineAt), EndedAt: cloneTime(runRecord.EndedAt),
			CreatedAt: runRecord.CreatedAt.UTC(), UpdatedAt: runRecord.UpdatedAt.UTC(),
		},
		State: append(json.RawMessage(nil), state...), EventHead: runRecord.LastEventSeq,
	}
	if hasCheckpoint {
		snapshot.Checkpoint = &checkpoint
	}
	if hasResult {
		snapshot.Result = &result
	}
	return snapshot, nil
}

func kernelEventsFrom(records []models.KernelEventRecord) ([]kernel.Event, error) {
	events := make([]kernel.Event, 0, len(records))
	for _, record := range records {
		data := json.RawMessage(nil)
		if record.DataJSON != "" {
			data = json.RawMessage(record.DataJSON)
			if !json.Valid(data) {
				return nil, errPersistedKernelEventJSON
			}
		}
		events = append(events, kernel.Event{
			Seq: record.Seq, Type: record.Type, Message: record.Message,
			Data: append(json.RawMessage(nil), data...), CreatedAt: record.CreatedAt.UTC(),
		})
	}
	return events, nil
}

func marshalOptional(value interface{}) (string, error) {
	if value == nil {
		return "", nil
	}
	switch typed := value.(type) {
	case *kernel.Checkpoint:
		if typed == nil {
			return "", nil
		}
	case *kernel.Result:
		if typed == nil {
			return "", nil
		}
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func unmarshalCheckpoint(value string) (kernel.Checkpoint, bool, error) {
	if value == "" || value == "null" {
		return kernel.Checkpoint{}, false, nil
	}
	var checkpoint kernel.Checkpoint
	if err := json.Unmarshal([]byte(value), &checkpoint); err != nil {
		return kernel.Checkpoint{}, false, err
	}
	return checkpoint, true, nil
}

func unmarshalResult(value string) (kernel.Result, bool, error) {
	if value == "" || value == "null" {
		return kernel.Result{}, false, nil
	}
	var result kernel.Result
	if err := json.Unmarshal([]byte(value), &result); err != nil {
		return kernel.Result{}, false, err
	}
	return result, true, nil
}

func cloneTime(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	cloned := value.UTC()
	return &cloned
}

func translateKernelError(err error) error {
	if err == nil {
		return nil
	}
	message := strings.ToLower(err.Error())
	if strings.Contains(message, "database table is locked") || strings.Contains(message, "database is locked") {
		return kernel.ErrConflict
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return kernel.ErrNotFound
	}
	if isKernelUniqueConstraint(err) {
		return kernel.ErrAlreadyExists
	}
	return err
}

func translateKernelApplyError(err error) error {
	return translateKernelError(err)
}
