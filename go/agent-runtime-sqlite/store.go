package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget/sqlledger"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel/statehistory"
)

type encodedRecord struct {
	run        []byte
	state      []byte
	checkpoint []byte
	result     []byte
}

func encodeRecord(record kernel.Record) (encodedRecord, error) {
	if record.Run.ID == "" || record.Run.Revision == 0 || !json.Valid(record.State) {
		return encodedRecord{}, ErrInvalidRecord
	}
	for _, value := range []time.Time{record.Run.CreatedAt, record.Run.UpdatedAt} {
		if _, err := storedNanoseconds(value); err != nil {
			return encodedRecord{}, err
		}
	}
	for _, optional := range []*time.Time{record.Run.DeadlineAt, record.Run.EndedAt} {
		if optional != nil {
			if _, err := storedNanoseconds(*optional); err != nil {
				return encodedRecord{}, err
			}
		}
	}
	run, err := json.Marshal(record.Run)
	if err != nil {
		return encodedRecord{}, err
	}
	value := encodedRecord{run: run, state: append([]byte(nil), record.State...)}
	if record.Checkpoint != nil {
		value.checkpoint, err = json.Marshal(record.Checkpoint)
		if err != nil {
			return encodedRecord{}, err
		}
	}
	if record.Result != nil {
		value.result, err = json.Marshal(record.Result)
		if err != nil {
			return encodedRecord{}, err
		}
	}
	return value, nil
}

type persistedEvent struct {
	Type             string          `json:"type"`
	Message          string          `json:"message,omitempty"`
	Data             json.RawMessage `json:"data,omitempty"`
	Wakeup           bool            `json:"wakeup,omitempty"`
	WakeupAt         *time.Time      `json:"wakeupAt,omitempty"`
	WakeupGeneration uint64          `json:"wakeupGeneration,omitempty"`
}

func encodeEvents(drafts []kernel.EventDraft) ([]byte, error) {
	values := make([]persistedEvent, len(drafts))
	for i, draft := range drafts {
		if len(draft.Data) != 0 && !json.Valid(draft.Data) {
			return nil, ErrInvalidRecord
		}
		if draft.WakeupAt != nil {
			if _, err := storedNanoseconds(*draft.WakeupAt); err != nil {
				return nil, err
			}
		}
		values[i] = persistedEvent{
			Type: draft.Type, Message: draft.Message,
			Data:   append(json.RawMessage(nil), draft.Data...),
			Wakeup: draft.Wakeup, WakeupAt: draft.WakeupAt,
			WakeupGeneration: draft.WakeupGeneration,
		}
	}
	return json.Marshal(values)
}

func decodeEvents(raw []byte) ([]kernel.EventDraft, error) {
	var events []persistedEvent
	if err := json.Unmarshal(raw, &events); err != nil {
		return nil, fmt.Errorf("%w: persisted transition events: %w", ErrInvalidRecord, err)
	}
	result := make([]kernel.EventDraft, 0, len(events))
	for _, event := range events {
		if len(event.Data) != 0 && !json.Valid(event.Data) {
			return nil, ErrInvalidRecord
		}
		result = append(result, kernel.EventDraft{
			Type: event.Type, Message: event.Message,
			Data:   append(json.RawMessage(nil), event.Data...),
			Wakeup: event.Wakeup, WakeupAt: event.WakeupAt,
			WakeupGeneration: event.WakeupGeneration,
		})
	}
	return result, nil
}

func commitFingerprint(encoded encodedRecord, transitionEvents []byte) string {
	digest := sha256.New()
	// Length-prefixed parts exclude concatenation ambiguity.
	for _, part := range [][]byte{encoded.run, encoded.state, encoded.checkpoint, encoded.result, transitionEvents} {
		_, _ = fmt.Fprintf(digest, "%d:", len(part))
		_, _ = digest.Write(part)
	}
	return hex.EncodeToString(digest.Sum(nil))
}

func writeEvents(ctx context.Context, tx *sql.Tx, runID string, firstSeq int64, at time.Time, events []kernel.EventDraft) error {
	timestamp, err := storedNanoseconds(at)
	if err != nil {
		return err
	}
	for i, e := range events {
		var data []byte
		if len(e.Data) > 0 {
			data = e.Data
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO runtime_events(run_id,seq,event_type,message,data_json,created_ns)
			  VALUES(?,?,?,?,?,?)`, runID, firstSeq+int64(i)+1, e.Type, e.Message, data, timestamp)
		if err != nil {
			return err
		}
	}
	return nil
}

func writeReady(ctx context.Context, tx *sql.Tx, run kernel.Run, events []kernel.EventDraft, encodedEvents []byte) error {
	timestamp, err := storedNanoseconds(run.UpdatedAt)
	if err != nil {
		return err
	}
	// Every committed wakeup and terminal transition remains an unconsumed
	// fact until its own projector has ACKed it. A later Run revision is NOT
	// proof that a previous projection was delivered to a parent/host.
	if !kernel.NeedsTransitionProjection(run.Status, events) {
		return nil
	}
	workID := transitionID(run.ID, run.Revision)
	fingerprint := readyPayloadFingerprint(workID, run.ID, string(run.Kind), string(run.Status),
		run.Revision, timestamp, encodedEvents)
	_, err = tx.ExecContext(ctx,
		`INSERT INTO runtime_ready_work(work_id,run_id,kind,status,revision,events_json,payload_hash,committed_ns,available_ns)
          VALUES(?,?,?,?,?,?,?,?,?)`,
		workID, run.ID, string(run.Kind), string(run.Status), run.Revision, encodedEvents, fingerprint, timestamp, timestamp)
	return err
}

func writeCommitProof(ctx context.Context, tx *sql.Tx, run kernel.Run, fingerprint string) error {
	timestamp, err := storedNanoseconds(run.UpdatedAt)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO runtime_commit_proofs(run_id,revision,fingerprint,committed_ns)
		  VALUES(?,?,?,?)`, run.ID, run.Revision, fingerprint, timestamp)
	return err
}

func transitionID(runID string, revision uint64) string {
	return runID + ":" + strconv.FormatUint(revision, 10)
}

type queryRow interface{ Scan(...any) error }

func decodeSnapshot(ctx context.Context, q schemaQuery, row queryRow, selected *statehistory.Manifest) (kernel.Snapshot, error) {
	var rawRun, state, checkpoint, result []byte
	var revision int64
	var head int64
	if err := row.Scan(&rawRun, &state, &checkpoint, &result, &revision, &head); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return kernel.Snapshot{}, kernel.ErrNotFound
		}
		return kernel.Snapshot{}, err
	}
	var run kernel.Run
	if err := json.Unmarshal(rawRun, &run); err != nil {
		return kernel.Snapshot{}, fmt.Errorf("%w: run JSON: %w", ErrInvalidRecord, err)
	}
	if run.Revision != uint64(revision) || run.ID == "" {
		return kernel.Snapshot{}, ErrInvalidRecord
	}
	hot, manifest, e := statehistory.OpenPhysical(state)
	if e != nil {
		return kernel.Snapshot{}, fmt.Errorf("%w: %v", ErrInvalidRecord, e)
	}
	if selected != nil {
		*selected = manifest
	}
	if !manifest.Empty() {
		state, e = statehistory.Restore(hot, manifest, func(stream int, gen uint64, count int) ([]json.RawMessage, error) {
			return sqliteReadHistory(ctx, q, run.ID, stream, gen, count)
		})
		if e != nil {
			return kernel.Snapshot{}, fmt.Errorf("%w: %v", ErrInvalidRecord, e)
		}
	}

	// database/sql.Scan into *[]byte already makes an independent,
	// caller-owned copy (unlike RawBytes). Transfer that buffer to the
	// Snapshot: cloning it again only adds a full-State allocation.
	snapshot := kernel.Snapshot{Run: run, State: json.RawMessage(state), EventHead: head}
	if len(checkpoint) > 0 {
		var value kernel.Checkpoint
		if err := json.Unmarshal(checkpoint, &value); err != nil {
			return kernel.Snapshot{}, fmt.Errorf("%w: checkpoint: %w", ErrInvalidRecord, err)
		}
		snapshot.Checkpoint = &value
	}
	if len(result) > 0 {
		var value kernel.Result
		if err := json.Unmarshal(result, &value); err != nil {
			return kernel.Snapshot{}, fmt.Errorf("%w: result: %w", ErrInvalidRecord, err)
		}
		snapshot.Result = &value
	}
	return snapshot, nil
}

const readSnapshotSQL = `SELECT run_json,state_json,checkpoint_json,result_json,revision,event_head
	FROM runtime_runs WHERE run_id=?`

func loadTx(ctx context.Context, tx *sql.Tx, runID string) (kernel.Snapshot, error) {
	return decodeSnapshot(ctx, tx, tx.QueryRowContext(ctx, readSnapshotSQL, runID), nil)
}

// Create commits the Run, event journal, transition-based local ready-work
// projection and one revision-keyed commit proof in a single SQLite transaction.
func (s *Store) Create(ctx context.Context, record kernel.Record, drafts []kernel.EventDraft) (kernel.Snapshot, error) {
	if s == nil || s.db == nil || ctx == nil || strings.TrimSpace(record.Run.ID) == "" {
		return kernel.Snapshot{}, kernel.ErrInvalidInput
	}
	encoded, err := encodeRecord(record)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	events, err := encodeEvents(drafts)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return kernel.Snapshot{}, conflictOrDatabaseError(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err = sqliteReserveRunIdentity(ctx, tx, record.Run.ID); err != nil {
		return kernel.Snapshot{}, err
	}
	reservedEpoch := 0
	if record.ExecutionRequired {
		reservedEpoch = 1
	}
	if _, err = sqliteValidateLiveRunOwners(ctx, tx, record.Run); err != nil {
		return kernel.Snapshot{}, err
	}
	plan := statehistory.Prepare(string(record.Run.Kind), nil, record.State, statehistory.Manifest{}, record.Run.Revision)
	_, err = tx.ExecContext(ctx,
		`INSERT INTO runtime_runs(run_id,scope_id,kind,status,revision,run_json,state_json,checkpoint_json,result_json,event_head,execution_epoch)
          VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		record.Run.ID, record.Run.Actor.TenantID, string(record.Run.Kind), string(record.Run.Status), record.Run.Revision,
		encoded.run, plan.Physical(), encoded.checkpoint, encoded.result, len(drafts), reservedEpoch)
	if err != nil {
		if constraintError(err) {
			return kernel.Snapshot{}, fmt.Errorf("%w: %w", kernel.ErrAlreadyExists, err)
		}
		return kernel.Snapshot{}, conflictOrDatabaseError(err)
	}
	if e := sqliteAppendHistory(ctx, tx, record.Run.ID, plan.Appends); e != nil {
		return kernel.Snapshot{}, e
	}
	if e := sqliteValidateCreationRetry(ctx, tx, record.BudgetEnrollment); e != nil {
		return kernel.Snapshot{}, e
	}
	if e := kernel.EnrollRunBudget(ctx, sqlledger.Store{DB: tx}, record); e != nil {
		return kernel.Snapshot{}, conflictOrDatabaseError(e)
	}
	if err = writeEvents(ctx, tx, record.Run.ID, 0, record.Run.UpdatedAt, drafts); err != nil {
		return kernel.Snapshot{}, err
	}
	if err = writeReady(ctx, tx, record.Run, drafts, events); err != nil {
		return kernel.Snapshot{}, err
	}
	if err = writeCommitProof(ctx, tx, record.Run, commitFingerprint(encoded, events)); err != nil {
		return kernel.Snapshot{}, err
	}
	snapshot, err := loadTx(ctx, tx, record.Run.ID)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	if err = tx.Commit(); err != nil {
		return kernel.Snapshot{}, err
	}
	return snapshot, nil
}

// Load reads the authoritative aggregate without paging the event journal.
func (s *Store) Load(ctx context.Context, runID string) (kernel.Snapshot, error) {
	if s == nil || s.db == nil || ctx == nil || strings.TrimSpace(runID) == "" {
		return kernel.Snapshot{}, kernel.ErrInvalidInput
	}
	return decodeSnapshot(ctx, s.db, s.db.QueryRowContext(ctx, readSnapshotSQL, strings.TrimSpace(runID)), nil)
}

// Commit is the single Run/effect/usage mutation transaction.
func (s *Store) Commit(ctx context.Context, runID string, expectedRevision uint64, mutation kernel.StoreMutation, auth kernel.CommitAuthority) (snap kernel.Snapshot, revoked bool, err error) {
	lease, guard, recovery := auth.Lease, auth.Control, auth.Recovery
	if e := auth.Validate(runID, expectedRevision, mutation); e != nil {
		return kernel.Snapshot{}, false, e
	}
	if lease != nil && !validSQLiteExecutionLease(*lease) {
		return kernel.Snapshot{}, false, kernel.ErrInvalidInput
	}

	if s == nil || s.db == nil || ctx == nil || strings.TrimSpace(runID) == "" || expectedRevision == 0 {
		return kernel.Snapshot{}, false, kernel.ErrInvalidInput
	}
	p, managed, err := guard.ManagedCancellation(runID, expectedRevision, mutation)
	if err != nil {
		return kernel.Snapshot{}, false, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return kernel.Snapshot{}, false, conflictOrDatabaseError(err)
	}
	defer func() { _ = tx.Rollback() }()
	if mutation.Ledger != nil {
		if lease == nil && guard == nil && recovery == nil && (mutation.Record.Run.ParentRunID == "" || !mutation.PhysicalPermit.IsPresent()) {
			return kernel.Snapshot{}, false, kernel.ErrExecutionRequired
		}
	}
	// Read under the same writer transaction, never trust preflight parent
	// status or a matching revision observed before the writer lock.
	var manifest statehistory.Manifest
	current, readErr := decodeSnapshot(ctx, tx, tx.QueryRowContext(ctx, readSnapshotSQL, runID), &manifest)
	if readErr != nil {
		return kernel.Snapshot{}, false, readErr
	}
	var transfer kernel.ManagedTransfer
	if managed {
		var replay bool
		var e error
		transfer, mutation, replay, e = sqliteManagedControl(ctx, tx, current, p)
		if e != nil {
			return kernel.Snapshot{}, false, e
		}
		if replay {
			return current, false, nil
		}
	}
	encoded, err := encodeRecord(mutation.Record)
	if err != nil {
		return kernel.Snapshot{}, false, err
	}
	events, err := encodeEvents(mutation.Events)
	if err != nil {
		return kernel.Snapshot{}, false, err
	}

	accounting := sqlledger.Store{DB: tx}
	ledger, e := kernel.PlanRunBudgetMutation(ctx, accounting, current.Run, mutation, guard != nil)
	if e != nil {
		return kernel.Snapshot{}, false, conflictOrDatabaseError(e)
	}
	if e = accounting.Apply(ctx, runID, ledger); e != nil {
		return kernel.Snapshot{}, false, conflictOrDatabaseError(e)
	}
	// Read native authority in this same writer transaction before physical
	// fence precedence; control and opaque recovery have distinct authority.
	if lease == nil && guard == nil && recovery == nil {
		var authorityEpoch int64
		if err := tx.QueryRowContext(ctx, `SELECT execution_epoch FROM runtime_runs WHERE run_id=?`, runID).Scan(&authorityEpoch); err != nil {
			return kernel.Snapshot{}, false, err
		}
		if authorityEpoch > 0 {
			return kernel.Snapshot{}, false, kernel.ErrExecutionRequired
		}
	}
	if e := sqliteNativeEntryGate(ctx, tx, runID); e != nil {
		return kernel.Snapshot{}, false, e
	}
	// Only ordinary leased writes use this gate. Trusted approval and opaque
	// receipt recovery retain their separate same-transaction authority paths.
	if lease != nil && guard == nil && recovery == nil && current.Run.Status == kernel.RunStatusWaitingInput {
		original, grantErr := loadPhysicalGrant(ctx, tx, runID, "")
		if grantErr != nil && !errors.Is(grantErr, kernel.ErrNotFound) {
			return kernel.Snapshot{}, false, grantErr
		}
		if grantErr == nil && original.IsOwned() && !original.MatchesExecution(*lease) {
			return kernel.Snapshot{}, false, kernel.ErrExecutionConflict
		}
		var epoch, expiry, quarantine int64
		var owner, id string
		if e := tx.QueryRowContext(ctx, `SELECT execution_epoch,execution_owner,execution_lease_id,execution_expiry_ms,execution_quarantine_revision FROM runtime_runs WHERE run_id=?`, runID).Scan(&epoch, &owner, &id, &expiry, &quarantine); e != nil {
			return kernel.Snapshot{}, false, e
		}
		if quarantine != 0 {
			return kernel.Snapshot{}, false, kernel.ErrExecutionQuarantined
		}
		now, clockErr := sqliteExecutionNow(ctx, tx)
		if clockErr != nil {
			return kernel.Snapshot{}, false, clockErr
		}
		if epoch != int64(lease.Epoch) || owner != lease.OwnerID || id != lease.LeaseID || expiry <= now {
			return kernel.Snapshot{}, false, kernel.ErrExecutionConflict
		}
		return kernel.Snapshot{}, false, kernel.ErrExecutionRequired
	}
	if current.Run.ParentRunID != mutation.Record.Run.ParentRunID {
		return kernel.Snapshot{}, false, kernel.ErrExecutionConflict
	}
	if ((guard != nil && guard.Kind == kernel.ControlApproval) || (guard == nil && recovery == nil && mutation.Ledger != nil)) && current.Run.ParentRunID != "" {
		if _, err := sqliteValidateLiveRunOwners(ctx, tx, current.Run); err != nil {
			return kernel.Snapshot{}, false, err
		}
	}
	if recovery != nil {
		e := loadOwnedPhysicalGrant(ctx, tx, recovery.Grant)
		if errors.Is(e, kernel.ErrNotFound) {
			return kernel.Snapshot{}, false, kernel.ErrExecutionConflict
		}
		if e != nil {
			return kernel.Snapshot{}, false, e
		}
		completion, completionErr := loadPhysicalCallbackReturn(ctx, tx, recovery.Grant)
		if errors.Is(completionErr, kernel.ErrNotFound) {
			return kernel.Snapshot{}, false, kernel.ErrExecutionConflict
		}
		if completionErr != nil {
			return kernel.Snapshot{}, false, completionErr
		}
		native, _, e := sqliteManagedLease(ctx, tx, runID)
		if e != nil {
			return kernel.Snapshot{}, false, e
		}
		if e = kernel.ValidateOwnedPhysicalRecovery(recovery.Grant, current, native, expectedRevision, mutation, recovery.Permit, completion, 0); e != nil {
			return kernel.Snapshot{}, false, e
		}
	}
	// An owned Agent physical Grant fences ALL concurrent writes,
	// not just Cancel. Its scoped first-party Kernel Runtime provides one
	// per-revision proof; a public Grant ID or old Run revision cannot.
	rows, grantErr := tx.QueryContext(ctx,
		"SELECT "+effectGrantColumns+" FROM runtime_effects WHERE start_revision>0 AND "+activeEffectScope, runID, runID)
	if grantErr != nil {
		return kernel.Snapshot{}, false, grantErr
	}
	rootGrantFound := false
	var ownedControlGrant *kernel.ChildExecutionGrant
	var ownedControlLease kernel.ExecutionLease
	for rows.Next() {
		var g kernel.ChildExecutionGrant
		if scanErr := rows.Scan(&g.ID, &g.ChildRunID, &g.ExpectedRevision, &g.ExecutionOwnerID, &g.ExecutionLeaseID, &g.ExecutionEpoch, &g.AdmissionSourceHash, &g.AdmissionOperation); scanErr != nil {
			_ = rows.Close()
			return kernel.Snapshot{}, false, scanErr
		}
		if g.ChildRunID == runID {
			rootGrantFound = true
			if g.IsOwned() && guard != nil {
				bound, ok := mutation.PhysicalPermit.ExecutionLease()
				if guard.Kind != kernel.ControlApproval || !ok || !g.MatchesExecution(bound) || !mutation.PhysicalPermit.Matches(g, current) {
					_ = rows.Close()
					return kernel.Snapshot{}, false, kernel.ErrChildExecutionBusy
				}
				copyGrant := g
				ownedControlGrant = &copyGrant
				ownedControlLease = bound
			}
			if recovery != nil {
				if recovery.Grant != g || !recovery.Permit.Matches(g, current, mutation) {
					_ = rows.Close()
					return kernel.Snapshot{}, false, kernel.ErrExecutionConflict
				}
			} else {
				if g.IsOwned() && guard == nil && (lease == nil || !g.MatchesExecution(*lease)) {
					_ = rows.Close()
					return kernel.Snapshot{}, false, kernel.ErrExecutionConflict
				}
				if !mutation.PhysicalPermit.Matches(g, current) {
					_ = rows.Close()
					return kernel.Snapshot{}, false, kernel.ErrChildExecutionBusy
				}
			}
		} else {
			_ = rows.Close()
			return kernel.Snapshot{}, false, kernel.ErrChildExecutionBusy
		}
	}
	if scanErr := rows.Err(); scanErr != nil {
		_ = rows.Close()
		return kernel.Snapshot{}, false, scanErr
	}
	if closeErr := rows.Close(); closeErr != nil {
		return kernel.Snapshot{}, false, closeErr
	}
	if ownedControlGrant != nil {
		if err = sqliteBoundLeaseCurrent(ctx, tx, *ownedControlGrant, ownedControlLease, true); err != nil {
			return kernel.Snapshot{}, false, err
		}
	}
	if !rootGrantFound && mutation.PhysicalPermit.IsPresent() {
		return kernel.Snapshot{}, false, kernel.ErrExecutionConflict
	}
	if guard != nil {
		current := current
		if readErr != nil {
			return kernel.Snapshot{}, false, readErr
		}
		if current.Run.Revision != expectedRevision {
			return kernel.Snapshot{}, false, kernel.ErrConflict
		}
		nowMS, clockErr := sqliteExecutionNow(ctx, tx)
		if clockErr != nil {
			return kernel.Snapshot{}, false, clockErr
		}
		if gateErr := kernel.ValidateControl(current, *guard, mutation, time.UnixMilli(nowMS).UTC()); gateErr != nil {
			return kernel.Snapshot{}, false, gateErr
		}
		var epoch, blockedRevision int64
		if queryErr := tx.QueryRowContext(ctx, `SELECT execution_epoch,execution_quarantine_revision FROM runtime_runs WHERE run_id=?`, runID).
			Scan(&epoch, &blockedRevision); queryErr != nil {
			return kernel.Snapshot{}, false, queryErr
		}
		if blockedRevision != 0 && mutation.Record.Run.Status == kernel.RunStatusRunning {
			return kernel.Snapshot{}, false, kernel.ErrExecutionQuarantined
		}
		if epoch == math.MaxInt64 {
			return kernel.Snapshot{}, false, kernel.ErrExecutionConflict
		}
		revoked = epoch > 0 && ownedControlGrant == nil
	}
	// The entire predicate is evaluated by SQLite while holding the same
	// writer transaction, so a takeover cannot race between lease verification
	// and the revision update. Claims/renewals also hold this DB writer lock.

	plan := statehistory.Prepare(string(mutation.Record.Run.Kind), current.State, mutation.Record.State, manifest, mutation.Record.Run.Revision)
	updateSQL := `UPDATE runtime_runs SET scope_id=?,kind=?,status=?,revision=?,run_json=?,state_json=?,
      checkpoint_json=?,result_json=?,event_head=event_head+?
      WHERE run_id=? AND revision=?`
	args := []any{mutation.Record.Run.Actor.TenantID, string(mutation.Record.Run.Kind),
		string(mutation.Record.Run.Status), mutation.Record.Run.Revision,
		encoded.run, plan.Physical(), encoded.checkpoint, encoded.result, len(mutation.Events),
		runID, expectedRevision}
	if guard != nil && ownedControlGrant != nil {
		nowMS, clockErr := sqliteExecutionNow(ctx, tx)
		if clockErr != nil {
			return kernel.Snapshot{}, false, clockErr
		}
		updateSQL += ` AND execution_epoch=? AND execution_owner=? AND execution_lease_id=? AND execution_expiry_ms>? AND execution_quarantine_revision=0`
		args = append(args, ownedControlLease.Epoch, ownedControlLease.OwnerID, ownedControlLease.LeaseID, nowMS)
	} else if guard != nil {
		// The write transaction already verified the exact existing gate.
		// CAS + epoch revocation + journal/proof/wakeup are a single commit.
		updateSQL = strings.Replace(updateSQL, "SET scope_id=?",
			`SET execution_epoch=CASE WHEN execution_epoch>0 THEN execution_epoch+1 ELSE 0 END,
             execution_owner='',execution_lease_id='',execution_expiry_ms=0,scope_id=?`, 1)
	} else if recovery != nil {
		g := recovery.Grant
		updateSQL += ` AND status='running' AND execution_epoch=? AND execution_owner=? AND execution_lease_id=? AND execution_quarantine_revision=0`
		args = append(args, g.ExecutionEpoch, g.ExecutionOwnerID, g.ExecutionLeaseID)
	} else if lease == nil {
		updateSQL += ` AND execution_epoch=0`
	} else {
		nowMS, clockErr := sqliteExecutionNow(ctx, tx)
		if clockErr != nil {
			return kernel.Snapshot{}, false, clockErr
		}
		updateSQL += ` AND status='running' AND execution_epoch=? AND execution_owner=?
          AND execution_lease_id=? AND execution_expiry_ms>?
          AND execution_quarantine_revision=0`
		args = append(args, lease.Epoch, lease.OwnerID, lease.LeaseID, nowMS)
	}
	if e := sqliteManagedMutation(ctx, tx, current, mutation, lease); e != nil {
		return kernel.Snapshot{}, false, e
	}
	updated, err := tx.ExecContext(ctx, updateSQL, args...)
	if err != nil {
		return kernel.Snapshot{}, false, conflictOrDatabaseError(err)
	}
	affected, err := updated.RowsAffected()
	if err != nil {
		return kernel.Snapshot{}, false, err
	}
	if affected != 1 {
		var actualRevision int64
		var authorityEpoch int64
		err = tx.QueryRowContext(ctx,
			`SELECT revision,execution_epoch FROM runtime_runs WHERE run_id=?`, runID).Scan(&actualRevision, &authorityEpoch)
		if errors.Is(err, sql.ErrNoRows) {
			return kernel.Snapshot{}, false, kernel.ErrNotFound
		}
		if err != nil {
			return kernel.Snapshot{}, false, err
		}
		// Never turn a stale execution token into a plain revision conflict.
		// This matters when a replacement owner has not changed revision.
		if guard != nil {
			return kernel.Snapshot{}, false, kernel.ErrConflict
		}
		if recovery != nil {
			return kernel.Snapshot{}, false, kernel.ErrExecutionConflict
		}
		if lease == nil && authorityEpoch != 0 {
			return kernel.Snapshot{}, false, kernel.ErrExecutionRequired
		}
		if lease != nil {
			var currentStatus string
			var quarantineRev int64
			err = tx.QueryRowContext(ctx, `SELECT status,execution_quarantine_revision FROM runtime_runs WHERE run_id=?`, runID).
				Scan(&currentStatus, &quarantineRev)
			if err != nil {
				return kernel.Snapshot{}, false, err
			}
			if quarantineRev != 0 {
				return kernel.Snapshot{}, false, kernel.ErrExecutionQuarantined
			}
			if currentStatus != string(kernel.RunStatusRunning) {
				return kernel.Snapshot{}, false, kernel.ErrExecutionRequired
			}
		}
		if lease != nil {
			// A different revision can be a legitimate same-owner CAS race,
			// but checking the token first preserves lease-fencing semantics.
			var epoch int64
			var owner, id string
			var expiry int64
			err = tx.QueryRowContext(ctx, `SELECT execution_epoch,execution_owner,execution_lease_id,execution_expiry_ms FROM runtime_runs WHERE run_id=?`, runID).Scan(&epoch, &owner, &id, &expiry)
			if err != nil {
				return kernel.Snapshot{}, false, err
			}
			nowMS, clockErr := sqliteExecutionNow(ctx, tx)
			if clockErr != nil {
				return kernel.Snapshot{}, false, clockErr
			}
			if epoch != int64(lease.Epoch) || owner != lease.OwnerID || id != lease.LeaseID || expiry <= nowMS {
				return kernel.Snapshot{}, false, kernel.ErrExecutionConflict
			}
		}
		return kernel.Snapshot{}, false, kernel.ErrConflict
	}
	if e := sqliteAppendHistory(ctx, tx, runID, plan.Appends); e != nil {
		return kernel.Snapshot{}, false, e
	}
	snapshot, err := commitRunJournal(ctx, tx, mutation, encoded, events)
	if err != nil {
		return kernel.Snapshot{}, false, err
	}
	if managed {
		transfer.ResultDigest = kernel.ManagedDigest(snapshot)
		if err = sqliteSaveManaged(ctx, tx, transfer); err != nil {
			return kernel.Snapshot{}, false, err
		}
	}
	if err = tx.Commit(); err != nil {
		return kernel.Snapshot{}, false, err
	}
	return snapshot, revoked, nil
}

// The qualified Run CAS has already committed its row within tx. Both
// ordinary control and managed cancellation write the same journal/proof.
func commitRunJournal(ctx context.Context, tx *sql.Tx, mutation kernel.StoreMutation, encoded encodedRecord, events []byte) (kernel.Snapshot, error) {
	runID := mutation.Record.Run.ID
	snapshot, err := loadTx(ctx, tx, runID)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	if err = writeEvents(ctx, tx, runID, snapshot.EventHead-int64(len(mutation.Events)), mutation.Record.Run.UpdatedAt, mutation.Events); err != nil {
		return kernel.Snapshot{}, err
	}
	if err = writeReady(ctx, tx, mutation.Record.Run, mutation.Events, events); err != nil {
		return kernel.Snapshot{}, err
	}
	if err = writeCommitProof(ctx, tx, mutation.Record.Run, commitFingerprint(encoded, events)); err != nil {
		return kernel.Snapshot{}, err
	}
	return snapshot, nil
}

func (s *Store) ListEvents(ctx context.Context, runID string, afterSeq int64, limit int) ([]kernel.Event, error) {
	if s == nil || s.db == nil || ctx == nil || strings.TrimSpace(runID) == "" || afterSeq < 0 || limit < 1 || limit > 10_000 {
		return nil, kernel.ErrInvalidInput
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT seq,event_type,message,data_json,created_ns FROM runtime_events
		  WHERE run_id=? AND seq>? ORDER BY seq LIMIT ?`, strings.TrimSpace(runID), afterSeq, limit)
	if err != nil {
		return nil, err
	}
	result := make([]kernel.Event, 0)
	for rows.Next() {
		var event kernel.Event
		var data []byte
		var timestamp int64
		if err = rows.Scan(&event.Seq, &event.Type, &event.Message, &data, &timestamp); err != nil {
			break
		}
		if len(data) > 0 && !json.Valid(data) {
			err = ErrInvalidRecord
			break
		}
		event.Data = append(json.RawMessage(nil), data...)
		event.CreatedAt = time.Unix(0, timestamp).UTC()
		result = append(result, event)
	}
	if scanErr := rows.Err(); err == nil {
		err = scanErr
	}
	_ = rows.Close()
	if err != nil {
		return nil, err
	}
	if len(result) == 0 {
		var count int
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM runtime_runs WHERE run_id=?`, runID).Scan(&count); err != nil {
			return nil, err
		}
		if count == 0 {
			return nil, kernel.ErrNotFound
		}
	}
	return result, nil
}
