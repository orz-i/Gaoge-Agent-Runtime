// Package kernelstore implements the shared relational kernel rules. Each
// adapter owns its locks, database clock, SQL predicates and transaction.
package kernelstore

import (
	"context"
	"math"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget/sqlledger"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

// NeedsLiveOwners exempts sealed receipts and authenticated stop controls.
func NeedsLiveOwners(a kernel.CommitAuthority) bool {
	return !a.ReceiptOnly() && (a.Control == nil || a.Control.Kind != kernel.ControlCancel && a.Control.Kind != kernel.ControlDeadline)
}

// CheckRevision binds the supplied evidence to the locked, original Run.
func CheckRevision(current kernel.Snapshot, revision uint64, m kernel.StoreMutation, a kernel.CommitAuthority) error {
	if current.Run.Revision != revision {
		return kernel.ErrConflict
	}
	return kernel.ValidateEffectCommit(current, m, a)
}

// CheckAuthority compares the stored execution fence to the database clock.
// The final UPDATE must still recheck expiry after any intervening lock wait.
// A control commit revokes a previously claimed epoch in that same UPDATE.
func CheckAuthority(current kernel.Snapshot, m kernel.StoreMutation, a kernel.CommitAuthority, stored kernel.ExecutionLease, quarantined bool, now time.Time) (revoke bool, err error) {
	if quarantined && NeedsLiveOwners(a) {
		return false, kernel.ErrExecutionQuarantined
	}
	if a.Control != nil {
		if err := kernel.ValidateControl(current, *a.Control, m, now); err != nil {
			return false, err
		}
		if stored.Epoch == math.MaxInt64 {
			return false, kernel.ErrExecutionConflict
		}
		return stored.Epoch > 0, nil
	}
	if a.ReceiptOnly() {
		return false, nil
	}
	if a.Lease == nil {
		if stored.Epoch > 0 || m.Ledger != nil || len(m.Effects) > 0 && !a.AllowsRemoteEffects(current.Run.Kind) {
			return false, kernel.ErrExecutionRequired
		}
	} else if !LeaseMatches(stored, *a.Lease, now) {
		return false, kernel.ErrExecutionConflict
	}
	return false, a.ValidateExecutionStatus(current.Run, m.Record.Run.Status)
}

// PlanEffects validates immutable inputs and receipt-only evidence before
// writing any row. Active effects exclude consumed and foreign Run identities.
// Check those separately to prevent a new pending effect reusing their IDs.
func PlanEffects(m *kernel.StoreMutation, a kernel.CommitAuthority, effects map[string]kernel.Effect, exists func(string) (bool, error)) error {
	if err := kernel.PlanStoppedEffects(m, a, effects); err != nil {
		return err
	}
	seen := make(map[string]bool, len(m.Effects))
	for _, c := range m.Effects {
		id := c.After.ID
		if seen[id] {
			return kernel.ErrInvalidInput
		}
		seen[id] = true
		var old *kernel.Effect
		if v, ok := effects[id]; ok {
			old = &v
		} else {
			found, err := exists(id)
			if err != nil {
				return err
			}
			if found {
				return kernel.ErrConflict
			}
		}
		if err := kernel.PlanEffect(old, c, m.Record.Run.ID, a.ReceiptOnly()); err != nil {
			return err
		}
		effects[id] = c.After
	}
	return kernel.ValidateEffectFrontier(m.Record.Run, effects)
}

// WriteEffects applies one CAS per original operation. A suppressed insert
// or stale phase must roll back the ledger and Run, even without a SQL error.
func WriteEffects(changes []kernel.EffectChange, write func(kernel.EffectChange) (int64, error)) error {
	for _, change := range changes {
		n, err := write(change)
		if err != nil {
			return err
		}
		if n != 1 {
			return kernel.ErrConflict
		}
	}
	return nil
}

// ApplyBudget joins the caller's transaction with its engine-specific locking.
func ApplyBudget(ctx context.Context, ledger sqlledger.Store, run kernel.Run, m kernel.StoreMutation, control bool) error {
	plan, err := kernel.PlanRunBudgetMutation(ctx, ledger, run, m, control)
	if err != nil {
		return err
	}
	return ledger.Apply(ctx, run.ID, plan)
}

func Terminal(status kernel.RunStatus) bool {
	return status == kernel.RunStatusCompleted || status == kernel.RunStatusFailed || status == kernel.RunStatusCancelled
}
