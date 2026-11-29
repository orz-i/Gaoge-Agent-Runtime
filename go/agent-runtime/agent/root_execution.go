package agent

import (
	"context"
	"errors"
	"math"
	"sync/atomic"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/internal/callbackscope"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

// ErrModelOutcomeUnknown retains the original dispatched invocation until an
// authoritative receipt exists. Claim/Run lease TTL never authorizes a resend.
var ErrModelOutcomeUnknown = errors.New("agent external model result is uncertain")
var ErrRootOutcomeUnknown = errors.New("agent original root callback result is uncertain")

type rootCallbackState struct {
	entered               atomic.Bool
	unknown               atomic.Bool
	approvalPolicyEntered atomic.Bool
	inputReadEntered      atomic.Bool
	summaryPhaseEntered   atomic.Bool
	toolApprovals         approvedToolCalls
	knownReturn           atomic.Pointer[committedAgentReturn]
}

func (runner *Runner) noteRootCallbackFailure(err error) {
	if err != nil && runner.rootCallbacks != nil {
		runner.rootCallbacks.unknown.Store(true)
	}
}

// committedAgentReturn qualifies only an exact native business failure
// or no-send yield from the original callback. Neither a Host-supplied error
// classification nor a clean-looking snapshot supplies this evidence.
type committedAgentReturn struct {
	runID    string
	revision uint64
	status   kernel.RunStatus
	cause    error
}

func (f *committedAgentReturn) matches(result, latest kernel.Snapshot, returned error) bool {
	return f != nil && f.cause != nil && f.runID != "" && f.revision != 0 &&
		result.Run.ID == f.runID && latest.Run.ID == f.runID && result.Run.Revision == f.revision && latest.Run.Revision == f.revision &&
		result.Run.Status == f.status && latest.Run.Status == f.status && sameOriginalToolError(f.cause, returned)
}

func (r *Runner) noteNativeAdmissionReturn(s kernel.Snapshot, cause error) {
	if r.rootCallbacks != nil && cause != nil && (s.Run.Status == kernel.RunStatusRunning || s.Run.Status == kernel.RunStatusWaitingInput || s.Run.Status == kernel.RunStatusPausedBudget) && knownAgentPhysicalSettlement(s) {
		r.rootCallbacks.knownReturn.Store(&committedAgentReturn{runID: s.Run.ID, revision: s.Run.Revision, status: s.Run.Status, cause: cause})
	}
}

// knownAgentPhysicalSettlement validates a persisted Feature state, including
// nonterminal wait/resume points, without treating pending external work as
// an automatic no-effect receipt. This is stricter than a Kernel RunStatus.
func knownAgentPhysicalSettlement(snapshot kernel.Snapshot) bool {
	state, err := decodeState(snapshot.State)
	return err == nil && knownPhysicalSettlement(state, true)
}

// defaultRunExecution preserves optional configuration, not unowned dispatch.
func defaultRunExecution(rt *kernel.Runtime, policy ExecutionPolicy) (*RunExecution, error) {
	owner, err := rt.NewID("agentowner")
	if err != nil {
		return nil, err
	}
	checkedAdd := func(a, b time.Duration) (time.Duration, bool) {
		if a < 0 || b < 0 || a > time.Duration(math.MaxInt64)-b {
			return 0, false
		}
		return a + b, true
	}
	attempts := time.Duration(policy.Tool.MaxAttempts)
	if attempts <= 0 || policy.Tool.Timeout > time.Duration(math.MaxInt64)/attempts {
		return nil, ErrInvalidRequest
	}
	toolWindow := policy.Tool.Timeout * attempts
	if attempts > 1 {
		delay, ok := checkedAdd(policy.Tool.MaxBackoff, policy.Tool.MaxBackoff/5)
		if !ok || delay > time.Duration(math.MaxInt64)/(attempts-1) {
			return nil, ErrInvalidRequest
		}
		toolWindow, ok = checkedAdd(toolWindow, delay*(attempts-1))
		if !ok {
			return nil, ErrInvalidRequest
		}
	}
	duration, ok := checkedAdd(max(policy.Model.Timeout, toolWindow), 5*time.Second)
	if !ok || duration > 24*time.Hour {
		return nil, ErrInvalidRequest
	}
	config := &RunExecution{OwnerID: owner, LeaseDuration: duration}
	if !validRunExecution(*config, policy) {
		return nil, ErrInvalidRequest
	}
	return config, nil
}

func knownRootPhysicalSettlement(snapshot kernel.Snapshot) bool {
	state, err := decodeState(snapshot.State)
	return err == nil && knownRootStatePhysicalSettlement(state)
}

// Callers that already validated the exact aggregate can use the same
// settlement predicate without decoding and restoring opaque evidence again.
func knownRootStatePhysicalSettlement(state runState) bool {
	return knownPhysicalSettlement(state, false)
}

// A borrowed Grant has no durable owned-return qualification for unconsumed
// Model receipts or external signals. Its settlement therefore stays strict.
func knownPhysicalSettlement(state runState, borrowed bool) bool {
	if state.ToolDispatchID != "" || state.deferredToolCount() != 0 || (state.ToolAdmission != nil && state.ToolAdmission.Phase == toolAdmissionEvaluating) || (borrowed && len(state.ExternalSignals) != 0) {
		return false
	}
	for _, inv := range state.ModelInvocations {
		if borrowed {
			if inv.Status != ModelInvocationConsumed {
				return false
			}
			continue
		}
		switch inv.Status {
		case ModelInvocationCompleted, ModelInvocationConsumed:
			if !validModelInvocationReceipt(inv) {
				return false
			}
		case ModelInvocationPending:
			if inv.DispatchAttempt != 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// withNativeSegment leases computation only. Actual provider/tool admissions
// and original results commit with the Run, independently of callback return.
func (r *Runner) withNativeSegment(ctx context.Context, current kernel.Snapshot, operation string, next func(context.Context, *Runner, kernel.Snapshot) (kernel.Snapshot, error)) (kernel.Snapshot, error) {
	rt := r.runtime
	lease, external := rt.BoundExecutionLease()
	if external && lease.RunID != current.Run.ID {
		return current, kernel.ErrExecutionConflict
	}
	if !external {
		var err error
		lease, err = rt.AcquireExecution(ctx, kernel.ExecutionAcquireRequest{RunID: current.Run.ID, OwnerID: r.runExecution.OwnerID, LeaseDuration: r.runExecution.LeaseDuration})
		if err != nil {
			return current, err
		}
		rt, err = rt.WithExecution(lease)
		if err != nil {
			return current, err
		}
		defer func() {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer cancel()
			_ = rt.ReleaseExecution(cleanup, lease)
		}()
	}
	scoped := *r
	scoped.runtime = rt
	scoped.activeRunLease = &lease
	scoped.externalRunLease = external
	scoped.rootCallbacks = &rootCallbackState{}
	lifetime := callbackscope.New(callbackscope.Binding{RunID: current.Run.ID, OwnerID: lease.OwnerID, LeaseID: lease.LeaseID, Epoch: lease.Epoch, Operation: operation}, r.boundedCallbacks)
	defer lifetime.Close()
	out, err := next(callbackscope.Bind(ctx, lifetime), &scoped, current)
	if out.Run.ID != "" {
		recordPhysicalObservation(ctx, out.Run.ID, PhysicalCallDurableYield)
	}
	return out, err
}

func collectBoundedCallbacks(d Dependencies) []any {
	var result []any
	if d.BoundedContext != nil {
		result = append(result, d.BoundedContext)
	}
	if d.BoundedBudget != nil {
		result = append(result, d.BoundedBudget)
	}
	if d.Inputs != nil {
		result = append(result, inputReadStage)
	}
	if d.ModelAdmissionBarrier != nil {
		result = append(result, d.ModelAdmissionBarrier)
	}
	if d.ToolTimeline != nil {
		result = append(result, d.ToolTimeline)
	}
	return result
}
