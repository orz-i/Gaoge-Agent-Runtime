package continuation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	queuecore "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/queue"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/runrelation"
)

// ErrorReporter receives non-transactional scheduling failures for host observability.
type ErrorReporter func(error)

// Scheduler converts committed Kernel transitions into idempotent delivery Jobs.
type Scheduler struct {
	outbox    kernel.TransitionOutbox
	queue     Enqueuer
	relations interface {
		GetByChild(context.Context, string) (runrelation.Relation, error)
	}
	runs      SnapshotLoader
	clock     kernel.Clock
	workerID  string
	jobPolicy queuecore.Policy

	// The pager bounds recovery work per tick. Cursor state is local
	// and disposable; durable per-relation handoff watermarks live in the Store.
	reconcilePager  runrelation.ReconciliationPager
	durableDelivery bool
	reconcileMu     sync.Mutex
	reconcileCursor string
}

// SchedulerDependencies explicitly provide transition projection dependencies.
type SchedulerDependencies struct {
	Outbox    kernel.TransitionOutbox
	Queue     Enqueuer
	Relations interface {
		GetByChild(context.Context, string) (runrelation.Relation, error)
	}
	Runs        SnapshotLoader
	Clock       kernel.Clock
	ProjectorID string
	// RequireDurableQueue rejects volatile queues for production reconciliation.
	// Redis persistence and retention still need host-side configuration.
	RequireDurableQueue bool
}

// Reconcile processes one bounded cursor page. Failure leaves the durable
// delivery watermark unchanged; subsequent pages proceed and wrap to retry.
func (scheduler *Scheduler) Reconcile(ctx context.Context) error {
	if scheduler == nil || ctx == nil {
		return ErrInvalidInput
	}
	scheduler.reconcileMu.Lock()
	defer scheduler.reconcileMu.Unlock()
	next, err := scheduler.reconcilePage(ctx, scheduler.reconcileCursor)
	scheduler.reconcileCursor = next
	return err
}

// ReconcilePage processes one bounded scan range for a short-lived host.
// Persist the returned cursor in the host's own scheduling bookkeeping even
// when individual candidates fail. Failed candidates remain unmarked and
// are reconsidered on the next wrap; a crash before cursor persistence is
// safe: a volatile queue never advances an enqueue watermark, and a durable
// queue preserves the original job identity. On
// cancellation, return the last processed position. Empty next means wrap.
// This stateless cursor form uses the same bounded scan as Reconcile.
func (scheduler *Scheduler) ReconcilePage(ctx context.Context, after string) (next string, err error) {
	if scheduler == nil || ctx == nil || scheduler.reconcilePager == nil {
		return after, ErrInvalidInput
	}
	scheduler.reconcileMu.Lock()
	defer scheduler.reconcileMu.Unlock()
	return scheduler.reconcilePage(ctx, after)
}

func (scheduler *Scheduler) reconcilePage(ctx context.Context, after string) (string, error) {
	if err := ctx.Err(); err != nil {
		return after, err
	}
	page, err := scheduler.reconcilePager.ListReconcilePage(ctx, after, runrelation.MaxReconcilePageSize)
	if err != nil {
		return after, err
	}
	result := page.RejectionError()
	next := after
	for _, candidate := range page.Candidates {
		if err = ctx.Err(); err != nil {
			return next, errors.Join(result, err)
		}
		e := scheduler.reconcileCandidate(ctx, candidate)
		if err = ctx.Err(); err != nil {
			return next, errors.Join(result, e, err)
		}
		result = errors.Join(result, e)
		next = candidate.Relation.ChildRunID
	}
	if err = ctx.Err(); err != nil {
		return next, errors.Join(result, err)
	}
	if page.HasMore {
		return page.NextCursor, result
	}
	return "", result
}

func (scheduler *Scheduler) reconcileCandidate(ctx context.Context, candidate runrelation.ReconciliationCandidate) error {
	if candidate.Relation.Kind != runrelation.KindDelegation {
		return fmt.Errorf("%w: retired RunRelation kind %q", ErrInvalidInput, candidate.Relation.Kind)
	}
	child, err := scheduler.runs.Load(ctx, candidate.Relation.ChildRunID)
	if errors.Is(err, kernel.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return scheduler.scheduleRelation(ctx, candidate, child)
}

// Project drains the durable committed-transition outbox. Queue identity makes
// retry after enqueue-before-ack idempotent: exact duplicate acceptance
// permits acknowledgement; a conflicting identity remains retryable.
func (scheduler *Scheduler) Project(ctx context.Context) error {
	if scheduler == nil || scheduler.outbox == nil {
		return ErrInvalidInput
	}
	now := scheduler.clock.Now().UTC()
	claims, err := scheduler.outbox.ClaimTransitions(ctx, kernel.TransitionClaimRequest{
		WorkerID: scheduler.workerID, Limit: 32, LeaseDuration: 30 * time.Second, Now: now,
	})
	if err != nil {
		return err
	}
	var result error
	for _, claim := range claims {
		projectErr := scheduler.projectTransition(ctx, claim.Transition)
		lease := kernel.TransitionLeaseRequest{
			TransitionID: claim.Transition.ID, LeaseID: claim.LeaseID, WorkerID: claim.WorkerID,
		}
		if projectErr == nil {
			result = errors.Join(result, scheduler.outbox.AckTransition(ctx, lease))
			continue
		}
		retryErr := scheduler.outbox.RetryTransition(ctx, kernel.TransitionRetryRequest{
			TransitionLeaseRequest: lease,
			AvailableAt:            now.Add(projectionBackoff(claim.Transition.Attempts)),
		})
		result = errors.Join(result, projectErr, retryErr)
	}
	return result
}

// NewScheduler creates a durable committed-transition projector.
func NewScheduler(dependencies SchedulerDependencies) (*Scheduler, error) {
	if dependencies.Outbox == nil || dependencies.Queue == nil || dependencies.Relations == nil || dependencies.Runs == nil {
		return nil, ErrInvalidInput
	}
	durable, ok := dependencies.Queue.(interface{ DurableQueue() bool })
	durableDelivery := ok && durable.DurableQueue()
	if dependencies.RequireDurableQueue && !durableDelivery {
		return nil, ErrDurableQueueRequired
	}
	if dependencies.Clock == nil {
		dependencies.Clock = schedulerClock{}
	}
	if strings.TrimSpace(dependencies.ProjectorID) == "" {
		dependencies.ProjectorID = randomWorkerID() + "-projector"
	}
	provider, ok := dependencies.Relations.(runrelation.ReconciliationProvider)
	if !ok {
		return nil, ErrInvalidInput
	}
	pager, ok := provider.ReconciliationPager()
	if !ok || pager == nil {
		return nil, ErrInvalidInput
	}
	return &Scheduler{
		outbox: dependencies.Outbox, queue: dependencies.Queue, relations: dependencies.Relations, runs: dependencies.Runs,
		clock: dependencies.Clock, workerID: strings.TrimSpace(dependencies.ProjectorID),
		reconcilePager: pager, durableDelivery: durableDelivery,
		jobPolicy: queuecore.Policy{
			MaxAttempts: 12, VisibilityTimeout: 2 * time.Minute,
			InitialBackoff: 250 * time.Millisecond, MaxBackoff: 30 * time.Second, BackoffMultiplier: 2,
			// A Redis lease expiry must never DLQ an unfenced Run. Only
			// a trusted Worker can confirm the PG quarantine before final Nack.
			RequireTerminalFence: true,
		},
	}, nil
}

func (scheduler *Scheduler) projectTransition(ctx context.Context, transition kernel.CommittedTransition) error {
	var result error
	if terminal(transition.Status) {
		result = errors.Join(result, scheduler.scheduleOwningParent(ctx, transition))
	}
	// One wakeup per original committed Run revision and wait generation.
	// When several events describe that wakeup, retain the earliest due time.
	due := make(map[uint64]*time.Time)
	for _, event := range transition.Events {
		if !event.Wakeup {
			continue
		}
		generation := event.WakeupGeneration
		previous, exists := due[generation]
		if !exists || previous != nil && (event.WakeupAt == nil || event.WakeupAt.Before(*previous)) {
			due[generation] = event.WakeupAt
		}
	}
	for generation, at := range due {
		trigger := TriggerRunReady
		if generation != 0 {
			trigger = TriggerToolWait
		}
		result = errors.Join(result, scheduler.schedule(ctx, Payload{
			SchemaVersion: SchemaVersion, RunID: transition.RunID, ExpectedRevision: transition.Revision,
			Trigger: trigger, SourceRunID: transition.RunID, SourceRevision: transition.Revision, WaitGeneration: generation,
		}, at))
	}
	return result
}

// Schedule creates or reuses one immutable continuation Job.
func (scheduler *Scheduler) Schedule(ctx context.Context, payload Payload) error {
	return scheduler.schedule(ctx, payload, nil)
}

func (scheduler *Scheduler) schedule(ctx context.Context, payload Payload, wakeupAt *time.Time) error {
	if scheduler == nil || scheduler.queue == nil {
		return ErrInvalidInput
	}
	normalized, err := normalizePayload(payload)
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return errors.Join(ErrInvalidInput, err)
	}
	availableAt := scheduler.continuationAvailableAt(normalized.Trigger)
	if wakeupAt != nil && wakeupAt.After(availableAt) {
		availableAt = wakeupAt.UTC()
	}
	_, err = scheduler.queue.Enqueue(ctx, queuecore.EnqueueRequest{
		Queue: QueueName, ClientJobID: clientJobID(normalized), Kind: JobKind,
		Payload: encoded, Priority: triggerPriority(normalized.Trigger),
		AvailableAt: availableAt, Policy: scheduler.jobPolicy,
	})
	return err
}

func (scheduler *Scheduler) scheduleOwningParent(ctx context.Context, transition kernel.CommittedTransition) error {
	relation, err := scheduler.relations.GetByChild(ctx, transition.RunID)
	if errors.Is(err, runrelation.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	child, err := scheduler.runs.Load(ctx, transition.RunID)
	if err != nil {
		return err
	}
	return scheduler.scheduleRelation(ctx, runrelation.ReconciliationCandidate{Relation: relation}, child)
}

func sameRelationTenant(parent, child kernel.Snapshot) bool {
	return parent.Run.Actor.TenantID != "" && parent.Run.Actor.TenantID == child.Run.Actor.TenantID
}

// The same delivery predicate serves committed-transition projection and
// periodic repair. The watermark is delivery progress, never Run authority.
func (scheduler *Scheduler) scheduleRelation(ctx context.Context, candidate runrelation.ReconciliationCandidate, child kernel.Snapshot) error {
	relation := candidate.Relation
	if relation.Kind != runrelation.KindDelegation {
		return fmt.Errorf("%w: retired RunRelation kind %q", ErrInvalidInput, relation.Kind)
	}
	if !terminal(child.Run.Status) {
		return nil
	}
	parent, err := scheduler.runs.Load(ctx, relation.ParentRunID)
	if errors.Is(err, kernel.ErrNotFound) {
		return nil
	}
	if err != nil || parent.Run.Status != kernel.RunStatusRunning {
		return err
	}
	if child.Run.ID != relation.ChildRunID || parent.Run.ID != relation.ParentRunID || !sameRelationTenant(parent, child) {
		return fmt.Errorf("%w: cross-tenant or mismatched run relation", ErrInvalidInput)
	}
	if candidate.LastParentRevision >= parent.Run.Revision && candidate.LastChildRevision >= child.Run.Revision {
		return nil
	}
	if err = scheduler.Schedule(ctx, Payload{SchemaVersion: SchemaVersion, RunID: parent.Run.ID,
		ExpectedRevision: parent.Run.Revision, Trigger: TriggerChildTerminal, SourceRunID: child.Run.ID, SourceRevision: child.Run.Revision}); err != nil {
		return err
	}
	if !scheduler.durableDelivery {
		return nil
	}
	return scheduler.reconcilePager.MarkEnqueued(ctx, child.Run.ID, parent.Run.Revision, child.Run.Revision)
}

func clientJobID(payload Payload) string {
	if payload.Trigger == TriggerChildTerminal {
		return fmt.Sprintf("%s:%s:%s:%d:%d", payload.Trigger, payload.RunID, payload.SourceRunID, payload.SourceRevision, payload.ExpectedRevision)
	}
	return fmt.Sprintf("%s:%s:%d:%d", payload.Trigger, payload.RunID, payload.SourceRevision, payload.WaitGeneration)
}

func triggerPriority(trigger Trigger) int {
	switch trigger {
	case TriggerChildTerminal:
		return 20
	case TriggerToolWait:
		return 10
	case TriggerRunReady:
		return 0
	default:
		return 0
	}
}

func (scheduler *Scheduler) continuationAvailableAt(trigger Trigger) time.Time {
	if trigger == TriggerChildTerminal {
		// A child may finish inside its parent's synchronous call stack. A short grace
		// window lets that stack commit first; the frozen parent revision then makes
		// the queued delivery a harmless stale no-op.
		return scheduler.clock.Now().UTC().Add(250 * time.Millisecond)
	}
	return time.Time{}
}

func projectionBackoff(attempt uint32) time.Duration {
	backoff := 250 * time.Millisecond
	for index := uint32(1); index < attempt && backoff < 30*time.Second; index++ {
		backoff *= 2
	}
	if backoff > 30*time.Second {
		return 30 * time.Second
	}
	return backoff
}

type schedulerClock struct{}

func (schedulerClock) Now() time.Time { return time.Now() }
