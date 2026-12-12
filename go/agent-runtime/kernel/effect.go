package kernel

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"strings"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/internal/featurecontrol"
)

// Effect is an actual model, summary, tool or remote operation, never the
// enclosing Agent callback. Pending means admitted: expiry cannot permit send.
type Effect struct {
	ID      string          `json:"id"`
	RunID   string          `json:"runID"`
	Kind    string          `json:"kind"`
	Input   json.RawMessage `json:"input"`
	Outcome json.RawMessage `json:"outcome,omitempty"`
	Phase   EffectPhase     `json:"phase"`
}

type EffectPhase string

const (
	EffectPending  EffectPhase = "pending"
	EffectRecorded EffectPhase = "recorded"
	EffectConsumed EffectPhase = "consumed"
)

var ErrEffectPending = errors.New("kernel operation has an unsettled original effect")
var ErrChildExecutionBusy = errors.New("kernel descendant execution is unsettled")

// EffectChange belongs to the same Run CAS and accounting transaction.
// Before=nil admits a new physical operation; it never adopts an old ID.
type EffectChange struct {
	Before *Effect
	After  Effect
}

// EffectTransitionTarget binds the entire native mutation, not merely its
// state bytes. The ledger keeps its existing canonical proposal encoding.
func EffectTransitionTarget(m Mutation, changes []EffectChange, frontier string) any {
	m.ErrorCode, m.ErrorDetail = strings.TrimSpace(m.ErrorCode), strings.TrimSpace(m.ErrorDetail)
	return struct {
		Mutation Mutation
		Changes  []EffectChange
		Frontier string
		Ledger   *budget.LedgerMutation
	}{m, changes, frontier, m.Ledger}
}

func Digest(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

func (e Effect) Valid() bool {
	return e.ID != "" && e.RunID != "" && e.Kind != "" && json.Valid(e.Input) &&
		((e.Phase == EffectPending && len(e.Outcome) == 0) ||
			((e.Phase == EffectRecorded || e.Phase == EffectConsumed) && json.Valid(e.Outcome)))
}

// PlanEffect validates original immutable input, exact outcome and one-way
// consumption. Adapters call it with locked native rows before writing anything.
func PlanEffect(current *Effect, change EffectChange, runID string, receiptOnly bool) error {
	next := change.After
	if !next.Valid() || next.RunID != runID || !reflect.DeepEqual(current, change.Before) {
		return ErrConflict
	}
	if current == nil {
		if receiptOnly || next.Phase != EffectPending {
			return ErrExecutionRequired
		}
		return nil
	}
	if current.ID != next.ID || current.RunID != next.RunID || current.Kind != next.Kind || !bytes.Equal(current.Input, next.Input) {
		return ErrInvalidInput
	}
	if current.Phase == EffectConsumed || current.Phase == EffectRecorded && !bytes.Equal(current.Outcome, next.Outcome) {
		return ErrConflict
	}
	if current.Phase == EffectPending && next.Phase != EffectRecorded && next.Phase != EffectConsumed || current.Phase == EffectRecorded && next.Phase != EffectConsumed {
		return ErrInvalidInput
	}
	return nil
}

// ApplyEffects seals only native operation transitions. The proof is issued
// inside the Agent reducer after validating original model/tool evidence.
func (r *Runtime) ApplyEffects(ctx context.Context, source Snapshot, m Mutation, changes []EffectChange, frontier string, proof *featurecontrol.Proof, receiptOnly bool) (Snapshot, error) {
	if r == nil || !proof.Matches(source.Run.ID, source.Run.Revision, "agent_effect_transition", Digest(source), m.State, EffectTransitionTarget(m, changes, frontier)) {
		return source, ErrInvalidInput
	}
	if receiptOnly && (m.Status != source.Run.Status || terminalStatus(m.Status)) {
		return source, ErrInvalidInput
	}
	if err := validateMutation(source, m); err != nil {
		return source, err
	}
	next := r.makeStoreMutation(source, m)
	next.Effects, next.Record.Run.Frontier = changes, frontier
	auth := CommitAuthority{Lease: r.execution, evidence: proof}
	if receiptOnly {
		auth = CommitAuthority{evidence: proof, receiptOnly: true}
	}
	out, _, err := r.store.Commit(ctx, source.Run.ID, source.Run.Revision, next, auth)
	return out, err
}

func (r *Runtime) LoadEffect(ctx context.Context, id string) (Effect, error) {
	if r == nil || id == "" {
		return Effect{}, ErrInvalidInput
	}
	return r.store.LoadEffect(ctx, id)
}

func (r *Runtime) BoundExecutionLease() (ExecutionLease, bool) {
	if r == nil || r.execution == nil {
		return ExecutionLease{}, false
	}
	return *r.execution, true
}

// ValidateEffectCommit prevents receipt-only recovery from becoming dispatch
// authority and prevents generic Apply from rewriting an operation frontier.
func ValidateEffectCommit(current Snapshot, m StoreMutation, a CommitAuthority) error {
	if current.Run.ID != m.Record.Run.ID || current.Run.Revision+1 != m.Record.Run.Revision {
		return ErrConflict
	}
	before, after := current.Run, m.Record.Run
	if before.Kind != after.Kind || before.Actor != after.Actor || before.Thread != after.Thread || before.RequestID != after.RequestID || before.ParentRunID != after.ParentRunID || before.LogicalParentRunID != after.LogicalParentRunID || before.BudgetScopeID != after.BudgetScopeID || before.Goal != after.Goal || !before.CreatedAt.Equal(after.CreatedAt) || !reflect.DeepEqual(before.DeadlineAt, after.DeadlineAt) {
		return ErrInvalidInput
	}
	if current.Run.Kind == "agent" && a.Control == nil && a.evidence == nil {
		return ErrExecutionRequired
	}
	if a.evidence == nil && (len(m.Effects) > 0 || m.Record.Run.Frontier != current.Run.Frontier) {
		return ErrExecutionRequired
	}
	if a.evidence != nil {
		mutation := Mutation{Ledger: m.Ledger, Status: after.Status, State: m.Record.State, Checkpoint: m.Record.Checkpoint, Result: m.Record.Result, ErrorCode: after.ErrorCode, ErrorDetail: after.ErrorDetail, Events: m.Events}
		if !a.evidence.Matches(current.Run.ID, current.Run.Revision, "agent_effect_transition", Digest(current), m.Record.State, EffectTransitionTarget(mutation, m.Effects, after.Frontier)) {
			return ErrInvalidInput
		}
	}
	if a.receiptOnly && (m.Record.Run.Status != current.Run.Status || len(m.Effects) == 0) {
		return ErrInvalidInput
	}
	return nil
}

func (a CommitAuthority) ReceiptOnly() bool { return a.receiptOnly }

// AllowsRemoteEffects is limited to a sealed protocol mutation on its shadow.
// The Store still arbitrates the original Run revision and ancestor bindings.
func (a CommitAuthority) AllowsRemoteEffects(kind RunKind) bool {
	return kind == "agent.remote" && a.evidence != nil
}

// ValidateExecutionStatus checks an ordinary commit after the Store has checked
// execution epoch and lease ownership. Unclaimed generic Runs can resume by CAS.
func (a CommitAuthority) ValidateExecutionStatus(run Run, next RunStatus) error {
	if run.Status == RunStatusRunning || a.AllowsRemoteEffects(run.Kind) {
		return nil
	}
	if a.Lease == nil && run.Kind != "agent" && run.Kind != "agent.remote" && next == RunStatusRunning &&
		(run.Status == RunStatusWaitingInput || run.Status == RunStatusPausedBudget || run.Status == RunStatusPausedUser) {
		return nil
	}
	return ErrExecutionRequired
}

// PlanStoppedEffects consumes already recorded outcomes when a stop wins the
// Run CAS. Pending outcomes still need evidence from their original executor.
// Store adapters call this only after validating the mutation and stop guard.
func PlanStoppedEffects(m *StoreMutation, authority CommitAuthority, effects map[string]Effect) error {
	if authority.Control == nil || authority.Control.Kind != ControlCancel && authority.Control.Kind != ControlDeadline {
		return nil
	}
	for _, effect := range effects {
		if effect.Phase == EffectPending {
			return ErrEffectPending
		}
		if effect.Phase == EffectRecorded {
			next := effect
			next.Phase = EffectConsumed
			m.Effects = append(m.Effects, EffectChange{Before: &effect, After: next})
			if m.Record.Run.Frontier == effect.ID {
				m.Record.Run.Frontier = ""
			}
		}
	}
	return nil
}

// ValidateEffectFrontier uses the adapter's locked original operation set.
func ValidateEffectFrontier(run Run, effects map[string]Effect) error {
	if run.Frontier != "" {
		v, ok := effects[run.Frontier]
		if !ok || v.RunID != run.ID || v.Phase == EffectConsumed {
			return ErrInvalidInput
		}
	}
	for _, e := range effects {
		if !e.Valid() || e.RunID != run.ID {
			return ErrInvalidInput
		}
		if terminalStatus(run.Status) && e.Phase != EffectConsumed {
			return ErrEffectPending
		}
	}
	return nil
}
