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
	if e := sqliteValidateCreationRetry(ctx, tx, record.Run.ID, record.RetryOf, record.CanRetryRoot(), record.BudgetEnrollment); e != nil {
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

// Commit atomically compares Run/fence, original operation and ledger.
func (s *Store) Commit(ctx context.Context, id string, rev uint64, m kernel.StoreMutation, a kernel.CommitAuthority) (kernel.Snapshot, bool, error) {
	if e := a.Validate(id, rev, m); e != nil {
		return kernel.Snapshot{}, false, e
	}
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return kernel.Snapshot{}, false, e
	}
	defer func() { _ = tx.Rollback() }()
	var manifest statehistory.Manifest
	current, e := decodeSnapshot(ctx, tx, tx.QueryRowContext(ctx, readSnapshotSQL, id), &manifest)
	if e != nil {
		return kernel.Snapshot{}, false, e
	}
	if current.Run.Revision != rev {
		return kernel.Snapshot{}, false, kernel.ErrConflict
	}
	if e = kernel.ValidateEffectCommit(current, m, a); e != nil {
		return kernel.Snapshot{}, false, e
	}
	var epoch, expiry, quarantine int64
	var owner, token string
	e = tx.QueryRowContext(ctx, `SELECT execution_epoch,execution_owner,execution_lease_id,execution_expiry_ms,execution_quarantine_revision FROM runtime_runs WHERE run_id=?`, id).Scan(&epoch, &owner, &token, &expiry, &quarantine)
	if e != nil {
		return kernel.Snapshot{}, false, e
	}
	now, e := sqliteExecutionNow(ctx, tx)
	if e != nil {
		return kernel.Snapshot{}, false, e
	}
	revoked := false
	if !a.ReceiptOnly() && (a.Control == nil || a.Control.Kind != kernel.ControlCancel && a.Control.Kind != kernel.ControlDeadline) {
		if _, e = sqliteValidateLiveRunOwners(ctx, tx, current.Run); e != nil {
			return kernel.Snapshot{}, false, e
		}
	}
	if a.Control != nil {
		if e = kernel.ValidateControl(current, *a.Control, m, time.UnixMilli(now).UTC()); e != nil {
			return kernel.Snapshot{}, false, e
		}
		if epoch == math.MaxInt64 {
			return kernel.Snapshot{}, false, kernel.ErrExecutionConflict
		}
		revoked = epoch > 0
	} else if !a.ReceiptOnly() {
		if a.Lease == nil {
			if epoch > 0 || m.Ledger != nil || len(m.Effects) > 0 && !a.AllowsRemoteEffects(current.Run.Kind) {
				return kernel.Snapshot{}, false, kernel.ErrExecutionRequired
			}
		} else if uint64(epoch) != a.Lease.Epoch || owner != a.Lease.OwnerID || token != a.Lease.LeaseID || expiry <= now {
			return kernel.Snapshot{}, false, kernel.ErrExecutionConflict
		}
		if quarantine != 0 {
			return kernel.Snapshot{}, false, kernel.ErrExecutionQuarantined
		}
		if current.Run.Status != kernel.RunStatusRunning && !a.AllowsRemoteEffects(current.Run.Kind) {
			return kernel.Snapshot{}, false, kernel.ErrExecutionRequired
		}
		if _, e = sqliteValidateLiveRunOwners(ctx, tx, current.Run); e != nil {
			return kernel.Snapshot{}, false, e
		}
	}
	rows, e := tx.QueryContext(ctx, `SELECT effect_id,run_id,kind,phase,input_json,outcome_json FROM runtime_effects WHERE run_id=? AND phase IN ('pending','recorded')`, id)
	if e != nil {
		return kernel.Snapshot{}, false, e
	}
	effects := map[string]kernel.Effect{}
	for rows.Next() {
		v, e := scanEffect(rows)
		if e != nil {
			_ = rows.Close()
			return kernel.Snapshot{}, false, e
		}
		effects[v.ID] = v
	}
	e = rows.Err()
	_ = rows.Close()
	if e != nil {
		return kernel.Snapshot{}, false, e
	}
	if e = kernel.PlanStoppedEffects(&m, a, effects); e != nil {
		return kernel.Snapshot{}, false, e
	}
	seen := map[string]bool{}
	for _, c := range m.Effects {
		if seen[c.After.ID] {
			return kernel.Snapshot{}, false, kernel.ErrInvalidInput
		}
		seen[c.After.ID] = true
		var old *kernel.Effect
		if v, ok := effects[c.After.ID]; ok {
			old = &v
		}
		if e = kernel.PlanEffect(old, c, id, a.ReceiptOnly()); e != nil {
			return kernel.Snapshot{}, false, e
		}
		effects[c.After.ID] = c.After
	}
	if e = kernel.ValidateEffectFrontier(m.Record.Run, effects); e != nil {
		return kernel.Snapshot{}, false, e
	}
	if m.Record.Run.Status == kernel.RunStatusCompleted || m.Record.Run.Status == kernel.RunStatusFailed || m.Record.Run.Status == kernel.RunStatusCancelled {
		var count int
		e = tx.QueryRowContext(ctx, `SELECT count(*) FROM runtime_runs WHERE (json_extract(CAST(run_json AS TEXT),'$.parentRunID')=? OR json_extract(CAST(run_json AS TEXT),'$.logicalParentRunID')=?) AND status NOT IN ('completed','failed','cancelled')`, id, id).Scan(&count)
		if e != nil {
			return kernel.Snapshot{}, false, e
		}
		if count != 0 {
			return kernel.Snapshot{}, false, kernel.ErrChildExecutionBusy
		}
	}
	accounting := sqlledger.Store{DB: tx}
	ledger, e := kernel.PlanRunBudgetMutation(ctx, accounting, current.Run, m, a.Control != nil)
	if e != nil {
		return kernel.Snapshot{}, false, e
	}
	if e = accounting.Apply(ctx, id, ledger); e != nil {
		return kernel.Snapshot{}, false, e
	}
	for _, c := range m.Effects {
		if c.Before == nil {
			_, e = tx.ExecContext(ctx, `INSERT INTO runtime_effects(effect_id,run_id,kind,phase,input_json,outcome_json) VALUES(?,?,?,?,?,?)`, c.After.ID, id, c.After.Kind, c.After.Phase, []byte(c.After.Input), []byte(c.After.Outcome))
		} else {
			_, e = tx.ExecContext(ctx, `UPDATE runtime_effects SET phase=?,outcome_json=? WHERE effect_id=? AND run_id=? AND phase=?`, c.After.Phase, []byte(c.After.Outcome), c.After.ID, id, c.Before.Phase)
		}
		if e != nil {
			return kernel.Snapshot{}, false, conflictOrDatabaseError(e)
		}
	}
	encoded, e := encodeRecord(m.Record)
	if e != nil {
		return kernel.Snapshot{}, false, e
	}
	events, e := encodeEvents(m.Events)
	if e != nil {
		return kernel.Snapshot{}, false, e
	}
	plan := statehistory.Prepare(string(current.Run.Kind), current.State, m.Record.State, manifest, m.Record.Run.Revision)
	update := `UPDATE runtime_runs SET scope_id=?,kind=?,status=?,revision=?,run_json=?,state_json=?,checkpoint_json=?,result_json=?,event_head=event_head+?`
	args := []any{m.Record.Run.Actor.TenantID, string(m.Record.Run.Kind), string(m.Record.Run.Status), m.Record.Run.Revision, encoded.run, plan.Physical(), encoded.checkpoint, encoded.result, len(m.Events)}
	if revoked {
		update += `,execution_epoch=execution_epoch+1,execution_owner='',execution_lease_id='',execution_expiry_ms=0`
	}
	update += ` WHERE run_id=? AND revision=?`
	args = append(args, id, rev)
	if a.Lease != nil {
		update += ` AND execution_epoch=? AND execution_owner=? AND execution_lease_id=? AND execution_expiry_ms>CAST(unixepoch('subsec')*1000 AS INTEGER)`
		args = append(args, a.Lease.Epoch, a.Lease.OwnerID, a.Lease.LeaseID)
	}
	res, e := tx.ExecContext(ctx, update, args...)
	if e != nil {
		return kernel.Snapshot{}, false, conflictOrDatabaseError(e)
	}
	n, e := res.RowsAffected()
	if e != nil {
		return kernel.Snapshot{}, false, e
	}
	if n != 1 {
		return kernel.Snapshot{}, false, kernel.ErrConflict
	}
	if e = sqliteAppendHistory(ctx, tx, id, plan.Appends); e != nil {
		return kernel.Snapshot{}, false, e
	}
	out, e := commitRunJournal(ctx, tx, m, encoded, events)
	if e != nil {
		return kernel.Snapshot{}, false, e
	}
	e = tx.Commit()
	return out, revoked, e
}

type effectScanner interface{ Scan(...any) error }

func scanEffect(row effectScanner) (kernel.Effect, error) {
	var v kernel.Effect
	var phase string
	var input, outcome []byte
	e := row.Scan(&v.ID, &v.RunID, &v.Kind, &phase, &input, &outcome)
	v.Input, v.Outcome = json.RawMessage(input), json.RawMessage(outcome)
	v.Phase = kernel.EffectPhase(phase)
	if errors.Is(e, sql.ErrNoRows) {
		e = kernel.ErrNotFound
	}
	return v, e
}
func (s *Store) LoadEffect(ctx context.Context, id string) (kernel.Effect, error) {
	return scanEffect(s.db.QueryRowContext(ctx, `SELECT effect_id,run_id,kind,phase,input_json,outcome_json FROM runtime_effects WHERE effect_id=?`, id))
}
func (s *Store) ListChildren(ctx context.Context, id string) ([]kernel.Snapshot, error) {
	rows, e := s.db.QueryContext(ctx, `SELECT run_id FROM runtime_runs WHERE json_extract(CAST(run_json AS TEXT),'$.parentRunID')=? OR json_extract(CAST(run_json AS TEXT),'$.logicalParentRunID')=? ORDER BY run_id`, id, id)
	if e != nil {
		return nil, e
	}
	var ids []string
	for rows.Next() {
		var id string
		if e = rows.Scan(&id); e != nil {
			_ = rows.Close()
			return nil, e
		}
		ids = append(ids, id)
	}
	e = rows.Err()
	_ = rows.Close()
	if e != nil {
		return nil, e
	}
	var out []kernel.Snapshot
	for _, id := range ids {
		v, e := s.Load(ctx, id)
		if e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, nil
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
