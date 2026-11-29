package kernel

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/internal/featurecontrol"
)

var (
	ErrInvalidInput  = errors.New("invalid kernel input")
	ErrNotFound      = errors.New("kernel run not found")
	ErrAlreadyExists = errors.New("kernel run already exists")
	ErrConflict      = errors.New("kernel run revision conflict")
	ErrTerminal      = errors.New("kernel run is terminal")
	ErrDeadline      = errors.New("kernel run deadline exceeded")
)

// Record is the feature-neutral data persisted atomically with a Run.
type Record struct {
	// ExecutionRequired is a creation-only Store hint: reserve Epoch 1 in
	// the SAME Create transaction before any legacy executor can act.
	// Existing/legacy Runs keep Epoch 0 and cannot switch modes implicitly.
	// This flag is NOT another persisted status or mutable Run field.
	ExecutionRequired bool
	BudgetEnrollment  *budget.RunEnrollment // creation-only, never a mutable binding
	RetryOf           string                // creation-only predecessor of a selected root Retry
	Run               Run
	State             json.RawMessage
	Checkpoint        *Checkpoint
	Result            *Result
}

func (r Record) CanRetryRoot() bool {
	return r.ExecutionRequired && r.Run.Kind == "agent" && RunParentID(r.Run) == ""
}

// NeedsTransitionProjection reports whether one committed transition must be
// retained for a future projector. Feature-owned events opt in explicitly;
// terminal transitions are always retained because they may wake an owning
// parent Run through a durable RunRelation.
func NeedsTransitionProjection(status RunStatus, events []EventDraft) bool {
	if terminalStatus(status) {
		return true
	}
	for _, event := range events {
		if event.Wakeup {
			return true
		}
	}
	return false
}

// StoreMutation is the fully validated replacement record for one CAS transition.
type StoreMutation struct {
	Record Record
	Events []EventDraft
	// Ledger is the original accounting CAS, committed or rolled back with the Run.
	// Only the existing fenced execution/control write paths may accept it.
	Ledger  *budget.LedgerMutation
	Effects []EffectChange
}

// CommitAuthority carries the original authority of one Run write. It is
// transient, never a second persisted execution identity. The zero value
// allows only the existing unclaimed/ancestor-fenced CAS.
type CommitAuthority struct {
	Lease       *ExecutionLease
	Control     *ControlGuard
	evidence    *featurecontrol.Proof
	receiptOnly bool
}

func LeaseCommit(l ExecutionLease) CommitAuthority { return CommitAuthority{Lease: &l} }
func ControlCommit(g ControlGuard) CommitAuthority { return CommitAuthority{Control: &g} }

// Validate checks the command shape only. The original authority is always
// qualified against locked Store facts by the committing adapter.
func (a CommitAuthority) Validate(id string, rev uint64, m StoreMutation) error {
	if id == "" || rev == 0 {
		return ErrInvalidInput
	}
	if a.Lease != nil {
		if a.Control != nil || a.receiptOnly || !validExecutionLease(*a.Lease) || a.Lease.RunID != id || m.Record.Run.ID != id || m.Record.Run.Revision != rev+1 {
			return ErrInvalidInput
		}
	}
	if a.evidence != nil && a.Control != nil {
		return ErrInvalidInput
	}
	if m.Record.Run.ID != id || m.Record.Run.Revision != rev+1 {
		return ErrConflict
	}
	return nil
}

// CommittedTransition is the feature-neutral durable projection of one
// successfully committed Run revision. Stores append it in the same atomic
// transaction as the aggregate CAS and Event journal append.
type CommittedTransition struct {
	ID          string
	RunID       string
	Kind        RunKind
	Status      RunStatus
	Revision    uint64
	Events      []EventDraft
	CommittedAt time.Time
	Attempts    uint32
}

// TransitionClaimRequest leases committed transitions to one projector. Now is
// caller supplied so deterministic stores/tests do not depend on wall clock.
type TransitionClaimRequest struct {
	WorkerID      string
	Limit         int
	LeaseDuration time.Duration
	Now           time.Time
}

// TransitionClaim is one leased committed transition.
type TransitionClaim struct {
	Transition CommittedTransition
	LeaseID    string
	WorkerID   string
	LeaseUntil time.Time
}

// TransitionLeaseRequest identifies the exact current delivery lease. The
// projector may ACK after the lease's nominal deadline if NO newer claim
// replaced its lease identity; this is a delivery acknowledgment, NOT Run
// execution authority. Superseded Worker IDs/lease IDs must fail closed.
type TransitionLeaseRequest struct {
	TransitionID string
	LeaseID      string
	WorkerID     string
}

// TransitionRetryRequest releases a failed projection for a later retry.
type TransitionRetryRequest struct {
	TransitionLeaseRequest
	AvailableAt time.Time
}

// TransitionOutbox is the feature-neutral durable committed-transition source.
// Consumers decide what, if any, feature action a transition implies.
type TransitionOutbox interface {
	ClaimTransitions(context.Context, TransitionClaimRequest) ([]TransitionClaim, error)
	AckTransition(context.Context, TransitionLeaseRequest) error
	RetryTransition(context.Context, TransitionRetryRequest) error
}

// EventJournal reads the append-only Run event stream independently of the
// hot aggregate Snapshot path. afterSeq is exclusive and limit is bounded.
type EventJournal interface {
	ListEvents(context.Context, string, int64, int) ([]Event, error)
}

// Store is the mandatory transactional execution boundary for Run state,
// ownership, physical effects, quarantine and recovery. Implementations must
// preserve the native atomicity of each method rather than advertise optional
// capability ports.
type Store interface {
	Create(context.Context, Record, []EventDraft) (Snapshot, error)
	DecideBeforeCreate(context.Context, RunCreationDecision) (RunCreationDecision, error)
	LoadCreationDecision(context.Context, string) (RunCreationDecision, error)
	Load(context.Context, string) (Snapshot, error)
	// Commit returns the committed snapshot and whether control revoked an owner.
	Commit(context.Context, string, uint64, StoreMutation, CommitAuthority) (Snapshot, bool, error)
	AcquireExecution(context.Context, ExecutionAcquireRequest) (ExecutionLease, error)
	RenewExecution(context.Context, ExecutionRenewRequest) (ExecutionLease, error)
	ReleaseExecution(context.Context, ExecutionLease) error
	// CheckExecution is a Store-time, pre-dispatch authorization check.
	// nil token allows only a Run never claimed by execution fencing.
	// It does not promise physical exactly-once effects after a check.
	CheckExecution(context.Context, string, *ExecutionLease) error
	LoadEffect(context.Context, string) (Effect, error)
	ListChildren(context.Context, string) ([]Snapshot, error)
	// Quarantine fences the current revision atomically; repair requires
	// the original trusted identity, never a Queue ACK.
	QuarantineExecution(context.Context, ExecutionQuarantine) error
	RepairExecutionQuarantine(context.Context, ExecutionQuarantine) error
	EventJournal
	TransitionOutbox
}
