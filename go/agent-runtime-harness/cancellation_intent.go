package harness

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

// cancellationSettlementTimeout bounds cancellation receipt and failure
// timeline writes when the original request has disconnected or expired.
// A single bounded context also covers native no-effect verification.
const cancellationSettlementTimeout = 5 * time.Second

func cancellationSettlementContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), cancellationSettlementTimeout)
}

// CancellationFenceParentItemID marks an admitted cancellation in the
// existing append-only Harness Item ledger. All Store implementations MUST
// serialize a new fence with Invocation/Interaction admission under the owning
// Turn lock. No independent cancellation state or SQL schema is introduced.
const CancellationFenceParentItemID = "harness.cancel.fence"

type cancellationElectionKey struct{}

func withCancellationElection(ctx context.Context, intent Item) context.Context {
	if intent.ID == "" {
		return ctx
	}
	return context.WithValue(ctx, cancellationElectionKey{}, cloneItem(intent))
}

func cancellationProtocol(intent Item) (string, bool) {
	f, ok := authorityStringFields(intent.Payload, "boundary", "runID", "protocol", "canceller")
	return f["canceller"], ok && f["protocol"] == "effects_v1" && f["canceller"] == "native"
}

// VerifiedCancellationFenceReceipt is the only durable settlement proof
// accepted by Memory, PostgreSQL/SQLite, and cancellation recovery. Merely
// finding a Completed Item with the same ParentItemID is insufficient: its
// original Turn, physical Run, boundary, and ordering must all agree.
// Multiple/contradictory receipts fail closed, including malformed siblings.
// ValidCancellationFenceIntentAdmission establishes one original, immutable
// cancellation operation before Store-allocated Seq exists. All Store
// adapters apply this same predicate at the first durable authorization.
func ValidCancellationFenceIntentAdmission(intent Item) bool {
	if intent.ID == "" || intent.TurnID == "" || intent.RunID == "" ||
		intent.Kind != ItemDiagnostic || intent.Status != ItemStarted ||
		intent.ParentItemID != CancellationFenceParentItemID || intent.InvocationID != "" {
		return false
	}
	admission, ok := authorityStringFields(intent.Payload, "boundary", "runID")
	if !ok {
		admission, ok = authorityStringFields(intent.Payload, "boundary", "runID", "protocol", "canceller")
		ok = ok && admission["protocol"] == "effects_v1" && admission["canceller"] == "native"
	}
	return ok && admission["boundary"] == "cancel_scope_pending" &&
		admission["runID"] == intent.RunID
}

func VerifiedCancellationFenceReceipt(intent Item, receipts []Item) bool {
	if intent.Seq == 0 || !ValidCancellationFenceIntentAdmission(intent) {
		return false
	}
	if len(receipts) != 1 {
		return false
	}
	receipt := receipts[0]
	if receipt.ID != stableID("hcancelclosed", intent.ID) ||
		receipt.ParentItemID != intent.ID ||
		receipt.Kind != ItemDiagnostic || receipt.Status != ItemCompleted ||
		receipt.TurnID != intent.TurnID || receipt.RunID != intent.RunID ||
		receipt.InvocationID != "" || receipt.Seq <= intent.Seq {
		return false
	}
	completion, ok := authorityStringFields(receipt.Payload, "boundary")
	return ok && completion["boundary"] == "cancel_scope_settled"
}

func cancellationFenceReceipts(items []Item) map[string][]Item {
	result := make(map[string][]Item)
	for _, item := range items {
		if item.ParentItemID != "" && item.ParentItemID != CancellationFenceParentItemID {
			result[item.ParentItemID] = append(result[item.ParentItemID], item)
		}
	}
	return result
}

func ActiveCancellationFence(items []Item) bool {
	receipts := cancellationFenceReceipts(items)
	for _, intent := range items {
		if intent.ParentItemID == CancellationFenceParentItemID &&
			!VerifiedCancellationFenceReceipt(intent, receipts[intent.ID]) {
			// Invalid original intent status/kind is not absence of an
			// intent. Damaged historical rows retain the physical fence.
			return true
		}
	}
	return false
}

func (runner *Runner) beginCancellationFence(ctx context.Context, turn Turn, runID string, original ...Invocation) (Item, bool, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return Item{}, false, ErrInvalidRequest
	}
	ctx, err := runner.bindCancellationAttempt(ctx, turn, runID, original...)
	if err != nil {
		return Item{}, false, err
	}
	id, err := runner.runtime.NewID("cancel")
	if err != nil {
		return Item{}, false, err
	}
	payload, err := json.Marshal(struct {
		Boundary  string `json:"boundary"`
		RunID     string `json:"runID"`
		Protocol  string `json:"protocol"`
		Canceller string `json:"canceller"`
	}{"cancel_scope_pending", runID, "effects_v1", "native"})
	if err != nil {
		return Item{}, false, err
	}
	now := runner.clock.Now().UTC()
	intent := Item{
		ID:           stableID("hcancel", turn.ID, runID, id),
		TurnID:       turn.ID,
		Kind:         ItemDiagnostic,
		Status:       ItemStarted,
		RunID:        runID,
		ParentItemID: CancellationFenceParentItemID,
		Payload:      payload,
		CreatedAt:    now, UpdatedAt: now,
	}
	saved, created, err := runner.store.AppendItem(ctx, intent)
	if errors.Is(err, ErrConflict) {
		// A previous cancellation may have observed an already-terminal
		// Failed/Completed root or cancelled the running root, then failed
		// remote descendant cleanup. Resume only after authoritative local
		// terminal proof, never on an uncommitted/running parent.
		resumed, resumeErr := runner.resumeCommittedCancellationFence(ctx, turn, runID)
		return resumed, false, resumeErr
	}
	if err != nil {
		return Item{}, false, err
	}
	if !created {
		return Item{}, false, ErrConflict
	}
	return saved, true, nil
}

func (runner *Runner) resumeCommittedCancellationFence(ctx context.Context, turn Turn, runID string) (Item, error) {
	items, err := runner.loadGlobalPhysicalEvidence(ctx, turn.ID)
	if err != nil {
		return Item{}, err
	}
	receipts := cancellationFenceReceipts(items)
	var elected Item
	for _, item := range items {
		if item.ParentItemID != CancellationFenceParentItemID || VerifiedCancellationFenceReceipt(item, receipts[item.ID]) {
			continue
		}
		if elected.ID != "" || !ValidCancellationFenceIntentAdmission(item) || item.TurnID != turn.ID || item.RunID != runID || item.Seq == 0 {
			return Item{}, ErrConflict
		}
		elected = item
	}
	source, protocol := cancellationProtocol(elected)
	if elected.ID == "" || !protocol || source != "native" {
		return Item{}, ErrCancellationOutcomeUnknown
	}
	snapshot, err := runner.runtime.Load(ctx, runID)
	terminal := err == nil && terminalRuntimeStatus(snapshot.Run.Status)
	if errors.Is(err, kernel.ErrNotFound) {
		var proofErr error
		terminal, proofErr = runner.missingRunCancellation(ctx, turn, runID, nil)
		if proofErr != nil {
			return Item{}, proofErr
		}
	}
	if !terminal && err != nil {
		return Item{}, errors.Join(ErrConflict, err)
	}
	items, err = runner.loadGlobalPhysicalEvidence(ctx, turn.ID)
	if err != nil {
		return Item{}, err
	}
	receipts = cancellationFenceReceipts(items)
	if !terminal && !runner.quiescentDelegationCancellationReady(ctx, runID, snapshot) &&
		!runner.nativeRootCancellationReady(ctx, turn, runID, snapshot) {
		return runner.resumeDeferredChildGrantCancellation(ctx, turn, runID, snapshot, items, receipts)
	}
	if elected.ID != "" {
		return elected, nil
	}
	return Item{}, ErrConflict
}

// finishCancellationFenceAfterRequest bounds durable completion without
// depending on a cancelled caller Context. An expired or lost acknowledgment
// is still an unknown receipt outcome: never infer a safe release from it.
func (runner *Runner) finishCancellationFenceAfterRequest(ctx context.Context, intent Item) error {
	if intent.ID == "" {
		return nil
	}
	settlementCtx, stopSettlement := cancellationSettlementContext(ctx)
	defer stopSettlement()
	err := runner.finishCancellationFence(settlementCtx, intent)
	return errors.Join(err, settlementCtx.Err())
}

func (runner *Runner) finishCancellationFence(ctx context.Context, intent Item) error {
	now := runner.clock.Now().UTC()
	payload := json.RawMessage(`{"boundary":"cancel_scope_settled"}`)
	_, _, err := runner.store.AppendItem(ctx, Item{
		ID: stableID("hcancelclosed", intent.ID), TurnID: intent.TurnID,
		Kind: ItemDiagnostic, Status: ItemCompleted,
		RunID: intent.RunID, ParentItemID: intent.ID,
		Payload: payload, CreatedAt: now, UpdatedAt: now,
	})
	return err
}

// The external-effect fence serializes the original external claim. The
// same read-only inspection runs before and after it; no native Invocation
// status is written before the Runtime accepts control.
func (runner *Runner) cancelPreflightWithIntent(
	ctx context.Context, turn Turn, rootRunID string,
	inspect func() error, original ...Invocation,
) (Item, error) {
	if err := inspect(); err != nil {
		return Item{}, err
	}
	owners, targets, _, err := runner.collectCancellationScope(ctx, turn, rootRunID)
	if err != nil {
		return Item{}, err
	}
	// Native Agent and persisted remote protocols own their admission CAS.
	// Only actual external Host callbacks or a not-yet-created opaque start
	// still need the existing external adapter fence. Product state does not
	// issue another claim over a persisted protocol operation.
	items, err := runner.loadGlobalPhysicalEvidence(ctx, turn.ID)
	if err != nil {
		return Item{}, err
	}
	host := ActiveCancellationFence(items) || PendingExecutionDispatch(items, "")
	interactions, err := runner.store.ListInteractions(ctx, turn.ID)
	if err != nil {
		return Item{}, err
	}
	for _, interaction := range interactions {
		if _, selected := targets[interaction.InvocationID]; selected {
			host = true
		}
	}
	for _, owner := range owners {
		if _, selected := targets[owner.ID]; !selected || owner.ParentItemID == "" {
			continue
		}
		if !isHandoffDelegationInvocation(owner) {
			proven, e := runner.missingRunCancellation(ctx, turn, owner.ExecutionRefID, nil)
			if e != nil {
				return Item{}, e
			}
			host = host || !proven
			continue
		}
		d, e := decodeFrozenHandoffDelegation(owner.Input)
		if e != nil || !d.NativeLocal && !d.Remote {
			host = true
			continue
		}
		if d.Remote {
			_, e = runner.runtime.Load(ctx, owner.ExecutionRefID)
			if errors.Is(e, kernel.ErrNotFound) {
				host = true
			} else if e != nil {
				return Item{}, e
			}
		}
	}
	if !host {
		_, err = runner.bindCancellationAttempt(ctx, turn, rootRunID, original...)
		return Item{}, err
	}
	intent, fresh, err := runner.beginCancellationFence(ctx, turn, rootRunID, original...)
	if err != nil {
		return Item{}, err
	}
	if err = inspect(); err != nil {
		if fresh {
			err = errors.Join(err, runner.finishCancellationFenceAfterRequest(ctx, intent))
		}
		return Item{}, err
	}
	return intent, nil
}
