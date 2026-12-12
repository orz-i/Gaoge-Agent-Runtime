package kernel

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"
)

// ErrExecutionConflict means the caller does not hold the current,
// unexpired authoritative Run execution lease. A queue claim or a matching
// Run revision alone never authorizes a model/Tool execution commit.
var (
	ErrExecutionConflict = errors.New("kernel execution lease is not current")
	ErrExecutionRequired = errors.New("kernel run requires fenced execution")
	// ErrExecutionBusy is a retryable Store write-lock error, NOT proof that
	// the Run's current owner/revision changed. It must never be ACKed as stale.
	ErrExecutionBusy = errors.New("kernel execution Store temporarily busy")
)

// ExecutionLease represents an exclusive, Store-authoritative execution
// segment. Epoch advances on takeover even when Run.Revision is unchanged.
// The opaque LeaseID is a separate claim identity, not a queue lease.
// ExpiresAt is informational. Store-owned time and persisted expiry determine
// whether the stable (RunID, Epoch, OwnerID, LeaseID) token remains valid;
// renewing it does not require rebinding a Runtime/Agent loop.
type ExecutionLease struct {
	RunID     string
	OwnerID   string
	LeaseID   string
	Epoch     uint64
	ExpiresAt time.Time
}

// ExecutionAcquireRequest is a request for an owner-exclusive Run segment.
// Store adapters MUST obtain current time from their own authoritative clock,
// not trust a caller-supplied Now.
type ExecutionAcquireRequest struct {
	RunID         string
	OwnerID       string
	LeaseDuration time.Duration
}

// ExecutionRenewRequest extends the Store expiry of the existing stable
// execution identity without rotating the owner's token.
type ExecutionRenewRequest struct {
	Lease         ExecutionLease
	LeaseDuration time.Duration
}

// PlanExecutionAcquire is the shared lease transition, evaluated only with
// native Store time and the current locked Run/owner. It never writes.
func PlanExecutionAcquire(run Run, current ExecutionLease, now time.Time, q ExecutionAcquireRequest, token string, quarantined bool) (ExecutionLease, error) {
	if !validExecutionAcquireRequest(q) || q.RunID != run.ID || token == "" {
		return ExecutionLease{}, ErrInvalidInput
	}
	switch run.Status {
	case RunStatusCompleted, RunStatusFailed, RunStatusCancelled:
		return ExecutionLease{}, ErrTerminal
	case RunStatusRunning:
	case RunStatusWaitingInput:
		if run.Kind != "agent" || current.Epoch == 0 {
			return ExecutionLease{}, ErrExecutionConflict
		}
	case RunStatusPausedBudget, RunStatusPausedUser:
		return ExecutionLease{}, ErrExecutionConflict
	default:
		return ExecutionLease{}, ErrExecutionConflict
	}
	if quarantined {
		return ExecutionLease{}, ErrExecutionQuarantined
	}
	if current.Epoch == 0 {
		return ExecutionLease{}, ErrExecutionRequired
	}
	if current.Epoch >= math.MaxInt64 || now.Before(current.ExpiresAt) {
		return ExecutionLease{}, ErrExecutionConflict
	}
	ttl := ((q.LeaseDuration + time.Millisecond - 1) / time.Millisecond) * time.Millisecond
	return ExecutionLease{RunID: run.ID, OwnerID: strings.TrimSpace(q.OwnerID), LeaseID: token, Epoch: current.Epoch + 1, ExpiresAt: now.Add(ttl)}, nil
}

// WithExecution returns a scoped Runtime bound to one exact lease.
// It uses the same immutable Kernel dependencies, but normal Runtime.Apply
// automatically routes the commit through Store's fenced transaction.
// A plain Runtime can still Load; it CANNOT mutate the claimed Run without
// explicit execution authority.
func (runtime *Runtime) WithExecution(lease ExecutionLease) (*Runtime, error) {
	if runtime == nil || !validExecutionLease(lease) {
		return nil, ErrInvalidInput
	}
	bound := *runtime
	bound.execution = &lease
	return &bound, nil
}

// AcquireExecution obtains a fenced execution segment using Store time.
func (runtime *Runtime) AcquireExecution(ctx context.Context, request ExecutionAcquireRequest) (ExecutionLease, error) {
	if runtime == nil || !validExecutionAcquireRequest(request) {
		return ExecutionLease{}, ErrInvalidInput
	}
	return runtime.store.AcquireExecution(ctx, request)
}

// RenewExecution keeps the bearer token stable. Expired segments cannot be revived.
func (runtime *Runtime) RenewExecution(ctx context.Context, request ExecutionRenewRequest) (ExecutionLease, error) {
	if runtime == nil || !validExecutionLease(request.Lease) || !validExecutionDuration(request.LeaseDuration) {
		return ExecutionLease{}, ErrInvalidInput
	}
	return runtime.store.RenewExecution(ctx, request)
}

// ReleaseExecution relinquishes the segment; a new claim increments epoch.
func (runtime *Runtime) ReleaseExecution(ctx context.Context, lease ExecutionLease) error {
	if runtime == nil || !validExecutionLease(lease) {
		return ErrInvalidInput
	}
	return runtime.store.ReleaseExecution(ctx, lease)
}

const maxExecutionLeaseDuration = 24 * time.Hour

func validExecutionDuration(ttl time.Duration) bool {
	return ttl >= time.Millisecond && ttl <= maxExecutionLeaseDuration
}
func validExecutionAcquireRequest(r ExecutionAcquireRequest) bool {
	return strings.TrimSpace(r.RunID) != "" && strings.TrimSpace(r.OwnerID) != "" && validExecutionDuration(r.LeaseDuration)
}
func validExecutionLease(l ExecutionLease) bool {
	return strings.TrimSpace(l.RunID) != "" && strings.TrimSpace(l.OwnerID) != "" &&
		strings.TrimSpace(l.LeaseID) != "" && l.Epoch > 0 && !l.ExpiresAt.IsZero()
}

// The lease cannot be forged by simply replacing RunID on a bound Runtime:
// Apply enforces the expected Run ID and exact Store lease in one transaction.
func (runtime *Runtime) validBoundRun(runID string) bool {
	return runtime.execution == nil || (validExecutionLease(*runtime.execution) && runtime.execution.RunID == runID)
}

// RequireExecution validates current Store authority BEFORE a Feature
// dispatches a Model or Tool. Store CAS fencing remains independently
// enforced at commit.
func (runtime *Runtime) RequireExecution(ctx context.Context, runID string) error {
	if runtime == nil || ctx == nil || strings.TrimSpace(runID) == "" {
		return ErrInvalidInput
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !runtime.validBoundRun(runID) {
		return ErrExecutionConflict
	}
	return runtime.store.CheckExecution(ctx, runID, runtime.execution)
}
