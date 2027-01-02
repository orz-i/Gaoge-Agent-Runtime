package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-postgres/models"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget/sqlledger"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel/statehistory"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/internal/kernelstore"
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
	authority kernel.CommitAuthority,
) (kernel.Snapshot, error) {
	// Commit already holds the Run lock. Recheck expiry using the engine
	// clock after any intervening ledger or effect lock waits.
	lease := authority.Lease
	query := db.Model(&models.KernelRunRecord{}).Where("run_id = ? AND revision = ? AND parent_run_id = ? AND budget_scope_id = ? AND logical_parent_run_id = ?", runID, expectedRevision, updatedModel.ParentRunID, updatedModel.BudgetScopeID, updatedModel.LogicalParentRunID)
	if !authority.ReceiptOnly() && authority.Control == nil {
		if lease == nil {
			query = query.Where("execution_epoch = ?", 0)
		} else {
			query = query.Where(`status = ? AND execution_epoch = ? AND execution_owner = ? AND
            execution_lease_id = ? AND execution_quarantine_revision = 0`,
				string(kernel.RunStatusRunning), lease.Epoch, lease.OwnerID, lease.LeaseID)
			if db.Name() == "postgres" {
				query = query.Where("execution_expires_at > clock_timestamp()")
			} else {
				// SQLite GORM is only a conformance fixture; the authoritative
				// production PostgreSQL path uses DB clock_timestamp() above.
				query = query.Where("execution_expires_at > ?", time.Now().UTC())
			}
		}
	}
	updates := kernelRunUpdates(updatedModel, len(mutation.Events))
	if authority.Control != nil {
		// One CAS revokes the old owner before any new worker can commit.
		// Never reset a claimed Run's epoch to zero.
		updates["execution_epoch"] = gorm.Expr("CASE WHEN execution_epoch > 0 THEN execution_epoch + 1 ELSE 0 END")
		updates["execution_owner"] = ""
		updates["execution_lease_id"] = ""
		updates["execution_expires_at"] = nil
	}
	result := query.Updates(updates)
	if result.Error != nil {
		return kernel.Snapshot{}, translateKernelError(result.Error)
	}
	if result.RowsAffected != 1 {
		if authority.Control != nil {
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
		if e := pgValidateLiveRunOwners(ctx, tx, record.Run); e != nil {
			return e
		}
		if createErr := tx.Create(&model).Error; createErr != nil {
			return translateKernelError(createErr)
		}
		if e := pgAppendHistory(tx, record.Run.ID, plan.Appends); e != nil {
			return e
		}
		scoped := &KernelStore{db: tx}
		if e := kernel.ValidateCreationRetry(ctx, record.Run.ID, record.RetryOf, record.CanRetryRoot(),
			record.BudgetEnrollment, scoped.Load, scoped.LoadCreationDecision); e != nil {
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

// Commit owns the locked Run, original operation and usage mutation.
func (s *KernelStore) Commit(ctx context.Context, id string, rev uint64, m kernel.StoreMutation, a kernel.CommitAuthority) (kernel.Snapshot, bool, error) {
	if s == nil || s.db == nil || ctx == nil {
		return kernel.Snapshot{}, false, kernel.ErrInvalidInput
	}
	if e := a.Validate(id, rev, m); e != nil {
		return kernel.Snapshot{}, false, e
	}
	var out kernel.Snapshot
	revoked := false
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		initial, e := (&KernelStore{db: tx}).Load(ctx, id)
		if e != nil {
			return e
		}
		if kernelstore.NeedsLiveOwners(a) {
			if e = pgValidateLiveRunOwners(ctx, tx, initial.Run); e != nil {
				return e
			}
		}
		row, e := lockKernelRun(tx, id)
		if e != nil {
			return e
		}
		current, e := kernelSnapshotFrom(tx, row)
		if e != nil {
			return e
		}
		if e = kernelstore.CheckRevision(current, rev, m, a); e != nil {
			return e
		}
		now, e := pgStoreNow(tx)
		if e != nil {
			return e
		}
		revoked, e = kernelstore.CheckAuthority(current, m, a, pgExecutionLease(row), row.ExecutionQuarantineRevision != 0, now)
		if e != nil {
			return e
		}
		var rows []models.KernelEffectRecord
		if e = tx.Where("run_id = ? AND phase IN ?", id, []kernel.EffectPhase{kernel.EffectPending, kernel.EffectRecorded}).Find(&rows).Error; e != nil {
			return e
		}
		effects := map[string]kernel.Effect{}
		for _, r := range rows {
			v := pgEffect(r)
			effects[v.ID] = v
		}
		if e = kernelstore.PlanEffects(&m, a, effects, func(effectID string) (bool, error) {
			var n int64
			err := tx.Model(&models.KernelEffectRecord{}).Where("id = ?", effectID).Count(&n).Error
			return n != 0, err
		}); e != nil {
			return e
		}
		if kernelstore.Terminal(m.Record.Run.Status) {
			var count int64
			if e = tx.Model(&models.KernelRunRecord{}).Where("(parent_run_id = ? OR logical_parent_run_id = ?) AND status NOT IN ?", id, id, []string{"completed", "failed", "cancelled"}).Count(&count).Error; e != nil {
				return e
			}
			if count != 0 {
				return kernel.ErrChildExecutionBusy
			}
		}
		accounting := sqlledger.Store{DB: tx.Statement.ConnPool, Lock: tx.Name() == "postgres"}
		if e = kernelstore.ApplyBudget(ctx, accounting, current.Run, m, a.Control != nil); e != nil {
			return e
		}
		if e = kernelstore.WriteEffects(m.Effects, func(c kernel.EffectChange) (int64, error) {
			v := models.KernelEffectRecord{ID: c.After.ID, RunID: id, Kind: c.After.Kind, Phase: string(c.After.Phase), InputJSON: string(c.After.Input), OutcomeJSON: string(c.After.Outcome)}
			var result *gorm.DB
			if c.Before == nil {
				result = tx.Create(&v)
			} else {
				result = tx.Model(&models.KernelEffectRecord{}).Where("id = ? AND run_id = ? AND phase = ?", v.ID, id, string(c.Before.Phase)).Updates(map[string]any{"phase": v.Phase, "outcome_json": v.OutcomeJSON})
			}
			return result.RowsAffected, translateKernelError(result.Error)
		}); e != nil {
			return e
		}
		updated, e := kernelRunRecordFrom(m.Record, 0)
		if e != nil {
			return e
		}
		_, manifest, e := statehistory.OpenPhysical(json.RawMessage(row.StateJSON))
		if e != nil {
			return e
		}
		plan := statehistory.Prepare(string(current.Run.Kind), current.State, m.Record.State, manifest, m.Record.Run.Revision)
		updated.StateJSON = string(plan.Physical())
		out, e = s.applyKernelMutation(tx, id, rev, updated, plan, m, a)
		return e
	})
	return out, revoked, err
}

func pgEffect(v models.KernelEffectRecord) kernel.Effect {
	return kernel.Effect{ID: v.ID, RunID: v.RunID, Kind: v.Kind, Phase: kernel.EffectPhase(v.Phase), Input: json.RawMessage(v.InputJSON), Outcome: append(json.RawMessage(nil), v.OutcomeJSON...)}
}
func (s *KernelStore) LoadEffect(ctx context.Context, id string) (kernel.Effect, error) {
	var row models.KernelEffectRecord
	e := s.db.WithContext(ctx).Where("id = ?", id).First(&row).Error
	return pgEffect(row), translateKernelError(e)
}
func (s *KernelStore) ListChildren(ctx context.Context, id string) ([]kernel.Snapshot, error) {
	var rows []models.KernelRunRecord
	e := s.db.WithContext(ctx).Where("parent_run_id = ? OR logical_parent_run_id = ?", id, id).Order("run_id").Find(&rows).Error
	if e != nil {
		return nil, e
	}
	var out []kernel.Snapshot
	for _, r := range rows {
		v, e := kernelSnapshotFrom(s.db.WithContext(ctx), r)
		if e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, nil
}
func pgExecutionLease(r models.KernelRunRecord) kernel.ExecutionLease {
	l := kernel.ExecutionLease{RunID: r.RunID, OwnerID: r.ExecutionOwner, LeaseID: r.ExecutionLeaseID, Epoch: r.ExecutionEpoch}
	if r.ExecutionExpiresAt != nil {
		l.ExpiresAt = *r.ExecutionExpiresAt
	}
	return l
}

// ClaimTransitions leases committed transitions to one projector. PostgreSQL
// uses row locks with SKIP LOCKED so multiple projector workers can drain the
// same outbox without serializing unrelated rows; SQLite conformance tests use
// the same transaction without the PostgreSQL-only locking clause.
func (store *KernelStore) ClaimTransitions(
	ctx context.Context,
	request kernel.TransitionClaimRequest,
) ([]kernel.TransitionClaim, error) {
	if store == nil || store.db == nil || ctx == nil || !kernelstore.ValidClaim(request) {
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
				} else if !kernelstore.ValidProjection(record.ID, record.RunID, record.Revision, transition.Status, transition.Events) {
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
						return translateKernelError(result.Error)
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
					return translateKernelError(result.Error)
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
	if store == nil || store.db == nil || ctx == nil || !kernelstore.ValidTransitionLease(request) {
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
	if store == nil || store.db == nil || ctx == nil || !kernelstore.ValidRetry(request) {
		return kernel.ErrInvalidInput
	}
	result := store.db.WithContext(ctx).Model(&models.KernelTransitionOutboxRecord{}).
		Where("id = ? AND lease_id = ? AND worker_id = ? AND quarantine_code = ?", request.TransitionID, request.LeaseID, request.WorkerID, "").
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
	checkpointJSON, err := kernelstore.OptionalJSON(record.Checkpoint)
	if err != nil {
		return models.KernelRunRecord{}, err
	}
	resultJSON, err := kernelstore.OptionalJSON(record.Result)
	if err != nil {
		return models.KernelRunRecord{}, err
	}
	if !json.Valid(record.State) {
		return models.KernelRunRecord{}, errKernelStateJSON
	}
	return models.KernelRunRecord{
		Frontier: record.Run.Frontier, RunID: record.Run.ID, RequestID: record.Run.RequestID, ParentRunID: record.Run.ParentRunID, BudgetScopeID: record.Run.BudgetScopeID, LogicalParentRunID: record.Run.LogicalParentRunID, Kind: string(record.Run.Kind),
		TenantID: record.Run.Actor.TenantID, ActorID: record.Run.Actor.ActorID,
		ThreadKind: record.Run.Thread.Kind, ThreadID: record.Run.Thread.ID,
		Goal: record.Run.Goal, Status: string(record.Run.Status), Revision: record.Run.Revision,
		ErrorCode: record.Run.ErrorCode, ErrorDetail: record.Run.ErrorDetail,
		DeadlineAt: cloneTime(record.Run.DeadlineAt), EndedAt: cloneTime(record.Run.EndedAt),
		StateJSON: string(record.State), CheckpointJSON: string(checkpointJSON), ResultJSON: string(resultJSON),
		LastEventSeq: lastEventSeq, CreatedAt: record.Run.CreatedAt.UTC(), UpdatedAt: record.Run.UpdatedAt.UTC(),
	}, nil
}

func kernelRunUpdates(record models.KernelRunRecord, eventCount int) map[string]interface{} {
	return map[string]interface{}{
		"frontier": record.Frontier, "request_id": record.RequestID, "parent_run_id": record.ParentRunID, "kind": record.Kind,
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
	encoded, err := kernelstore.EncodeTransition(drafts)
	if err != nil {
		return errKernelEventJSON
	}
	record := models.KernelTransitionOutboxRecord{
		ID: kernelstore.TransitionID(run.ID, run.Revision), RunID: run.ID,
		Kind: string(run.Kind), Status: string(run.Status), Revision: run.Revision,
		EventsJSON: string(encoded), CommittedAt: run.UpdatedAt.UTC(), AvailableAt: run.UpdatedAt.UTC(),
	}
	return translateKernelError(db.Create(&record).Error)
}

func kernelTransitionFrom(record models.KernelTransitionOutboxRecord) (kernel.CommittedTransition, error) {
	events, err := kernelstore.DecodeTransition([]byte(record.EventsJSON))
	if err != nil {
		return kernel.CommittedTransition{}, errPersistedKernelEventJSON
	}
	return kernel.CommittedTransition{
		ID: record.ID, RunID: record.RunID, Kind: kernel.RunKind(record.Kind),
		Status: kernel.RunStatus(record.Status), Revision: record.Revision,
		Events:      events,
		CommittedAt: record.CommittedAt.UTC(), Attempts: record.Attempts,
	}, nil
}

func pgRun(runRecord models.KernelRunRecord) kernel.Run {
	return kernel.Run{
		Frontier: runRecord.Frontier, ID: runRecord.RunID, Kind: kernel.RunKind(runRecord.Kind),
		Actor:     kernel.ActorRef{TenantID: runRecord.TenantID, ActorID: runRecord.ActorID},
		Thread:    kernel.ThreadRef{Kind: runRecord.ThreadKind, ID: runRecord.ThreadID},
		RequestID: runRecord.RequestID, ParentRunID: runRecord.ParentRunID, BudgetScopeID: runRecord.BudgetScopeID, LogicalParentRunID: runRecord.LogicalParentRunID, Goal: runRecord.Goal,
		Status: kernel.RunStatus(runRecord.Status), Revision: runRecord.Revision,
		ErrorCode: runRecord.ErrorCode, ErrorDetail: runRecord.ErrorDetail,
		DeadlineAt: cloneTime(runRecord.DeadlineAt), EndedAt: cloneTime(runRecord.EndedAt),
		CreatedAt: runRecord.CreatedAt.UTC(), UpdatedAt: runRecord.UpdatedAt.UTC(),
	}
}

func kernelSnapshotFrom(db *gorm.DB, runRecord models.KernelRunRecord) (kernel.Snapshot, error) {
	snapshot, err := kernelstore.Snapshot(pgRun(runRecord), runRecord.LastEventSeq, []byte(runRecord.StateJSON), []byte(runRecord.CheckpointJSON), []byte(runRecord.ResultJSON), func(stream int, gen uint64, count int) ([]json.RawMessage, error) {
		return pgReadHistory(db, runRecord.RunID, stream, gen, count)
	}, nil)
	if err != nil {
		return kernel.Snapshot{}, errors.Join(errPersistedKernelStateJSON, err)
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

var _ kernel.Store = (*KernelStore)(nil)
