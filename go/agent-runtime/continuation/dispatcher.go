package continuation

import (
	"context"
	"errors"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

// Dispatcher routes a valid Job to the feature that owns the parent Run.
type Dispatcher struct {
	runs     SnapshotLoader
	resumers map[kernel.RunKind]Resumer
}

// NewDispatcher constructs a feature-neutral continuation router.
func NewDispatcher(runs SnapshotLoader, registrations ...ResumerRegistration) (*Dispatcher, error) {
	if runs == nil || len(registrations) == 0 {
		return nil, ErrInvalidInput
	}
	resumers := make(map[kernel.RunKind]Resumer, len(registrations))
	for _, registration := range registrations {
		if !validRegistrationKind(registration.kind) || registration.resumer == nil {
			return nil, ErrInvalidInput
		}
		if _, duplicate := resumers[registration.kind]; duplicate {
			return nil, ErrInvalidInput
		}
		resumers[registration.kind] = registration.resumer
	}
	return &Dispatcher{runs: runs, resumers: resumers}, nil
}

// Dispatch performs at most one successful revision-guarded feature resumption.
// A terminal Run can retire an old delivery. For a still-running Run, neither
// a missing Run nor a changed Revision proves Feature-owned work was consumed;
// the Worker must retain that candidate for trusted Feature/Host recovery.
func (dispatcher *Dispatcher) Dispatch(ctx context.Context, payload Payload) error {
	normalized, err := normalizePayload(payload)
	if err != nil {
		return err
	}
	attempts := 1
	stable := normalized.Trigger == TriggerChildTerminal || normalized.WaitGeneration != 0
	if stable {
		attempts = maxStableFactCASRetries
	}
	for range attempts {
		if err := ctx.Err(); err != nil {
			return err
		}
		snapshot, eligible, err := dispatcher.eligibleSnapshot(ctx, normalized)
		if err != nil || !eligible {
			return err
		}
		resumer, err := dispatcher.resumer(snapshot.Run.Kind)
		if err != nil {
			return err
		}
		var resumed kernel.Snapshot
		if normalized.WaitGeneration != 0 {
			wait, ok := resumer.(ToolWaitResumer)
			if !ok {
				return ErrUnsupportedRunKind
			}
			resumed, err = wait.ResumeToolWait(ctx, snapshot.Run.ID, snapshot.Run.Revision, normalized.WaitGeneration)
		} else {
			resumed, err = resumer.Resume(ctx, snapshot.Run.ID, snapshot.Run.Revision)
		}
		if errors.Is(err, kernel.ErrConflict) && stable {
			continue
		}
		return dispatcher.resumeResult(ctx, snapshot.Run.ID, resumed, err)
	}
	return kernel.ErrConflict
}

const maxStableFactCASRetries = 8

func (dispatcher *Dispatcher) eligibleSnapshot(
	ctx context.Context,
	payload Payload,
) (kernel.Snapshot, bool, error) {
	snapshot, err := dispatcher.runs.Load(ctx, payload.RunID)
	if errors.Is(err, kernel.ErrNotFound) {
		// The Job may be the only remaining durable evidence of unfinished
		// work. Never ACK merely because its Run is currently unreadable.
		return kernel.Snapshot{}, false, err
	}
	if err != nil {
		return kernel.Snapshot{}, false, err
	}
	// An unrecognized persisted status is poison, not an obsolete wakeup.
	// Leave the Queue job retryable for diagnosis instead of silently ACKing.
	switch snapshot.Run.Status {
	case kernel.RunStatusRunning, kernel.RunStatusWaitingInput, kernel.RunStatusPausedBudget, kernel.RunStatusPausedUser,
		kernel.RunStatusCompleted, kernel.RunStatusFailed, kernel.RunStatusCancelled:
	default:
		return kernel.Snapshot{}, false, kernel.ErrInvalidInput
	}
	// A renewable allowance must be granted explicitly by the owning host.
	// A stale wakeup cannot dispatch new work while the Run is paused.
	if snapshot.Run.Status != kernel.RunStatusRunning {
		return snapshot, false, nil
	}
	stableFact := payload.Trigger == TriggerChildTerminal || payload.WaitGeneration != 0
	if !stableFact && snapshot.Run.Revision != payload.ExpectedRevision {
		// A later CAS may only have committed unrelated metadata while this
		// wakeup is the last durable activation source. Neither blind replay
		// against the newer phase nor Queue ACK is safe without a Feature
		// consumption proof. Keep the original Job retryable for the host.
		return snapshot, false, kernel.ErrConflict
	}
	return snapshot, true, nil
}

// A terminal-looking Feature Snapshot is not proof of a committed Run,
// even when a custom Resumer returns nil error. Likewise ErrTerminal and
// ErrNotFound may describe a dependency rather than the parent Run.
func (dispatcher *Dispatcher) resumeResult(ctx context.Context, runID string, resumed kernel.Snapshot, resumeErr error) error {
	terminalResult := terminalSnapshotAfterResume(resumed)
	if !terminalResult {
		if resumeErr == nil {
			return nil
		}
		if !errors.Is(resumeErr, kernel.ErrTerminal) && !errors.Is(resumeErr, kernel.ErrNotFound) && !errors.Is(resumeErr, kernel.ErrConflict) {
			return resumeErr
		}
	}
	current, err := dispatcher.runs.Load(ctx, runID)
	if err != nil {
		// Resumer.ErrNotFound may describe an optional dependency, not
		// the Run. A missing *Run* is never an ACK proof either.
		return errors.Join(resumeErr, err)
	}
	if terminalSnapshotAfterResume(current) {
		return nil
	}
	if resumeErr == nil {
		return kernel.ErrConflict // A returned terminal result was never committed.
	}
	return resumeErr
}

// Terminal state is an ACK candidate only when loaded from the authoritative
// Run Store; a returned Feature Snapshot alone cannot settle an error.
func terminalSnapshotAfterResume(snapshot kernel.Snapshot) bool {
	switch snapshot.Run.Status {
	case kernel.RunStatusCompleted, kernel.RunStatusFailed, kernel.RunStatusCancelled:
		return snapshot.Run.ID != ""
	case kernel.RunStatusRunning, kernel.RunStatusWaitingInput, kernel.RunStatusPausedBudget, kernel.RunStatusPausedUser:
		return false
	default:
		return false
	}
}

func (dispatcher *Dispatcher) resumer(kind kernel.RunKind) (Resumer, error) {
	resumer, ok := dispatcher.resumers[kind]
	if !ok {
		return nil, ErrUnsupportedRunKind
	}
	return resumer, nil
}
