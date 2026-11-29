package agent

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

// ErrModelOutcomeUnknown retains the original dispatched invocation until an
// authoritative receipt exists. Claim/Run lease TTL never authorizes a resend.
var ErrModelOutcomeUnknown = errors.New("agent external model result is uncertain")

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

// withNativeSegment leases computation only. Actual provider/tool admissions
// and original results commit with the Run, independently of callback return.
func (r *Runner) withNativeSegment(ctx context.Context, current kernel.Snapshot, next func(context.Context, *Runner, kernel.Snapshot) (kernel.Snapshot, error)) (kernel.Snapshot, error) {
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
	scoped.runBudget = nil
	return next(ctx, &scoped, current)
}
