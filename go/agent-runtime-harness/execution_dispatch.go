package harness

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/plugin"
)

// ErrExecutionOutcomeUnknown means a Feature Start returned no authoritative
// Kernel Run snapshot without a proven no-effect outcome. The original Run ID
// and grant must be retained for reconciliation; Retry cannot rotate them.
var ErrExecutionOutcomeUnknown = errors.New("harness physical feature start outcome is unknown")

type dispatchProvenNoEffect struct{ cause error }

func (e dispatchProvenNoEffect) Error() string { return e.cause.Error() }
func (e dispatchProvenNoEffect) Unwrap() error { return e.cause }

func isDispatchProvenNoEffect(err error) bool {
	_, ok := err.(dispatchProvenNoEffect) //nolint:errorlint // Direct Harness-minted proof, not a wrapped error.
	return ok
}

// ExecutionDispatchParentItemID marks only an external Handoff start grant.
// New grants and cancellation intents serialize at the same existing Turn
// Store boundary. An unfinished grant prevents a competing cancellation from
// claiming it stopped the Feature; a cancelled Turn cannot admit a late grant.
const ExecutionDispatchParentItemID = "harness.execution.dispatch"

// executionDispatchReceiptIndex preserves every claimed settlement, including
// malformed and conflicting ones. Dropping a second receipt or an incorrect
// owner would turn inconsistent physical execution evidence into authority.
func executionDispatchReceiptIndex(items []Item) map[string][]Item {
	// Index only actual physical grant identities. Every child of one
	// grant counts, not just Diagnostic children: filtering out an
	// unexpected ItemKind would let one valid receipt hide a second
	// contradictory persisted fact.
	grants := make(map[string]struct{})
	for _, item := range items {
		if item.ParentItemID == ExecutionDispatchParentItemID {
			// A corrupted historical grant is still an original claim,
			// never proof that a physical operation did not occur.
			grants[item.ID] = struct{}{}
		}
	}
	byGrant := make(map[string][]Item)
	for _, item := range items {
		if _, owned := grants[item.ParentItemID]; owned {
			byGrant[item.ParentItemID] = append(byGrant[item.ParentItemID], item)
		}
	}
	return byGrant
}

// Only an original, explicitly external Handoff Start can create a Host
// dispatch fact. First-party start/resume/approval/allowance use Runtime.
func ValidExecutionDispatchGrantAdmission(grant Item) (string, bool) {
	if grant.ID == "" || grant.Kind != ItemDiagnostic || grant.Status != ItemStarted ||
		grant.ParentItemID != ExecutionDispatchParentItemID ||
		grant.TurnID == "" || grant.InvocationID == "" || grant.RunID == "" {
		return "", false
	}
	fields, ok := authorityStringFields(grant.Payload, "phase", "physicalRunID")
	if !ok || fields["phase"] != "handoff-start" || fields["physicalRunID"] != grant.RunID {
		return "", false
	}
	return "handoff-start", true
}

// A Host dispatch has no authority over a root or a native local child.
func HostExecutionDispatchOwnerAllowed(owner Invocation) bool {
	if !validInvocationExecutionAuthority(owner) || terminalInvocationStatus(owner.Status) ||
		!isHandoffDelegationInvocation(owner) {
		return false
	}
	d, err := decodeFrozenHandoffDelegation(owner.Input)
	return err == nil && !d.NativeLocal && d.ChildRunID == owner.ExecutionRefID
}

func ValidateHostExecutionDispatchOwner(grant Item, owner Invocation, status TurnStatus) error {
	if _, valid := ValidExecutionDispatchGrantAdmission(grant); !valid ||
		!validTurnStatus(status) || terminalTurnStatus(status) ||
		owner.ID != grant.InvocationID || owner.TurnID != grant.TurnID ||
		owner.ExecutionRefID != grant.RunID || !HostExecutionDispatchOwnerAllowed(owner) {
		return ErrConflict
	}
	return nil
}

// VerifiedExecutionDispatchGrant also requires the original Store-allocated
// Item sequence. An uncommitted request cannot be read as a settled grant.
func VerifiedExecutionDispatchGrant(grant Item) (string, bool) {
	if grant.Seq == 0 {
		return "", false
	}
	return ValidExecutionDispatchGrantAdmission(grant)
}

// VerifiedExecutionDispatchReceipt is the single durable grant-settlement
// contract used by the Memory and SQL Stores, retry, cancellation and native
// recovery. A physical grant has exactly ONE recognized completion fact,
// committed later in the same Turn with the exact Invocation and Run owner.
// A foreign/unknown/contradictory completion is NOT a settlement.
func VerifiedExecutionDispatchReceipt(grant Item, receipts []Item) (string, bool) {
	_, validGrant := VerifiedExecutionDispatchGrant(grant)
	if !validGrant {
		return "", false
	}
	var receipt Item
	count := 0
	for _, item := range receipts {
		if item.ParentItemID != grant.ID {
			continue
		}
		count++
		receipt = item
	}
	if count != 1 || receipt.ID != stableID("hdispatchdone", grant.ID) ||
		receipt.Kind != ItemDiagnostic ||
		receipt.Status != ItemCompleted ||
		receipt.TurnID != grant.TurnID || receipt.InvocationID != grant.InvocationID ||
		receipt.RunID != grant.RunID || receipt.Seq <= grant.Seq {
		return "", false
	}
	payload, ok := authorityStringFields(receipt.Payload, "boundary")
	if !ok {
		return "", false
	}
	switch payload["boundary"] {
	case "physical_dispatch_rejected", "handoff_start_returned":
		return payload["boundary"], true
	}
	return "", false
}

// ExecutionDispatchBlocksAdmission shares the exact receipt predicate
// between Store admission and the no-new-effect election. A Handoff Start
// may retry a definitive rejection, never an actually returned Start.
func ExecutionDispatchBlocksAdmission(grant Item, receipts []Item, requestedPhase string) bool {
	boundary, settled := VerifiedExecutionDispatchReceipt(grant, receipts)
	return !settled || requestedPhase == "handoff-start" && boundary != "physical_dispatch_rejected"
}
func PendingExecutionDispatch(items []Item, invocationID string) bool {
	return executionDispatchAdmissionBlocked(items, invocationID, "")
}
func executionDispatchAdmissionBlocked(items []Item, invocationID, phase string) bool {
	receipts := executionDispatchReceiptIndex(items)
	for _, item := range items {
		if item.ParentItemID != ExecutionDispatchParentItemID || (invocationID != "" && item.InvocationID != invocationID) {
			continue
		}
		if ExecutionDispatchBlocksAdmission(item, receipts[item.ID], phase) {
			return true
		}
	}
	return false
}

func (runner *Runner) pendingExecutionDispatch(
	ctx context.Context, turnID string, targets map[string]struct{}, targetRuns map[string]struct{},
) (bool, error) {
	items, err := runner.loadGlobalPhysicalEvidence(ctx, turnID)
	if err != nil {
		return false, err
	}
	receipts := executionDispatchReceiptIndex(items)
	for _, item := range items {
		if item.ParentItemID != ExecutionDispatchParentItemID {
			continue
		}
		if _, done := VerifiedExecutionDispatchReceipt(item, receipts[item.ID]); done {
			continue
		}
		if targets != nil {
			_, matchedOwner := targets[item.InvocationID]
			_, matchedRun := targetRuns[item.RunID]
			if !matchedOwner && !matchedRun {
				continue
			}
		}
		return true, nil
	}
	return false, nil
}

// A physically parented local child uses the original Host authorization
// context and the Runtime's own parent fences, never a Host dispatch grant.
func (runner *Runner) withPhysicalSubtaskApprovalDispatch(ctx context.Context, invocation Invocation, childRunID string,
	childRevision uint64, checkpointID string, physical func(context.Context) (kernel.Snapshot, error)) (kernel.Snapshot, error) {
	if childRevision == 0 || strings.TrimSpace(checkpointID) == "" || physical == nil {
		return kernel.Snapshot{}, ErrInvalidRequest
	}
	if err := runner.originalNativeCommand(ctx, invocation); err != nil {
		return kernel.Snapshot{}, err
	}
	child, err := runner.runtime.Load(ctx, childRunID)
	if err != nil || child.Run.Revision != childRevision || child.Checkpoint == nil || child.Checkpoint.ID != checkpointID {
		return kernel.Snapshot{}, errors.Join(ErrConflict, err)
	}
	if err = runner.verifyLocalApprovalRun(ctx, child); err != nil {
		return kernel.Snapshot{}, err
	}
	scope := subtaskApprovalDispatchScope{GrantID: checkpointID, ChildRunID: childRunID, Revision: childRevision, CheckpointID: checkpointID, active: new(atomic.Bool)}
	scope.active.Store(true)
	defer scope.active.Store(false)
	return physical(context.WithValue(ctx, subtaskApprovalDispatchContextKey{}, scope))
}

// Native callback names are shared by initial dispatch and original receipt recovery.
func nativeDispatchOperation(phase string) plugin.RunOperation {
	switch phase {
	case "start", "start-retry", "handoff-start":
		return plugin.RunStart
	case "resume":
		return plugin.RunResume
	case "resolve-approval", "resolve-subtask-approval":
		return plugin.RunResolveApproval
	default:
		return ""
	}
}

// beginPhysicalInvocationDispatch is reserved for genuinely external Handoff starts. Admission is serialized with cancellation and retry by
// the Store; the frozen root/ancestor Attempt check happens after the grant,
// before calling any physical executor. A failed pre-effect check settles the
// grant as definitive no-effect, without ever invoking the executor.
func (runner *Runner) beginExternalHandoff(ctx context.Context, invocation Invocation) (Item, error) {
	if runner == nil || runner.store == nil || runner.runtime == nil || runner.clock == nil ||
		!HostExecutionDispatchOwnerAllowed(invocation) {
		return Item{}, ErrInvalidRequest
	}
	if err := runner.requireInvocationRootModelOutputCeiling(ctx, invocation); err != nil {
		return Item{}, err
	}
	identifier, err := runner.runtime.NewID("dispatch")
	if err != nil {
		return Item{}, err
	}
	payload, err := json.Marshal(struct {
		Phase         string `json:"phase"`
		PhysicalRunID string `json:"physicalRunID,omitempty"`
	}{Phase: "handoff-start", PhysicalRunID: invocation.ExecutionRefID})
	if err != nil {
		return Item{}, err
	}
	now := runner.clock.Now().UTC()
	grant := Item{
		ID:     stableID("hdispatch", invocation.ID, invocation.ExecutionRefID, identifier),
		TurnID: invocation.TurnID, InvocationID: invocation.ID, RunID: invocation.ExecutionRefID,
		Kind: ItemDiagnostic, Status: ItemStarted,
		ParentItemID: ExecutionDispatchParentItemID, Payload: payload,
		CreatedAt: now, UpdatedAt: now,
	}
	_, fresh, appendErr := runner.store.AppendItem(ctx, grant)
	if appendErr != nil || !fresh {
		return Item{}, errors.Join(ErrConflict, appendErr)
	}
	if parentErr := runner.requireLiveInvocationParents(ctx, invocation); parentErr != nil {
		return Item{}, errors.Join(parentErr,
			runner.finishPhysicalDispatchGrant(ctx, grant, "physical_dispatch_rejected"))
	}
	return grant, nil
}

// The release is appended under the same immutable grant ID, including after
// caller cancellation. A duplicate ACK has the same deterministic identity.
func (runner *Runner) requireLiveInvocationParents(ctx context.Context, invocation Invocation) error {
	if invocation.ParentItemID == "" {
		return nil
	}
	proof, err := frozenChildRoot(invocation)
	if err != nil {
		return err
	}
	root, err := runner.loadFrozenChildRoot(ctx, invocation)
	if err != nil {
		return err
	}
	// Derive the same ordered transitive Attempt selection as admission.
	// Do not adopt a current Item owner or permit a missing ancestor.
	parents, err := runner.freezeChildParentAttempts(ctx, invocation.TurnID, invocation.ParentItemID, root, invocation.ID)
	if err != nil || !slices.Equal(parents, proof.Parents) {
		return errors.Join(ErrConflict, err)
	}
	if runner.runtime == nil {
		return ErrConflict
	}
	state, err := runner.runtime.Load(ctx, root.ExecutionRefID)
	if err != nil || state.Run.ID != root.ExecutionRefID || terminalRuntimeStatus(state.Run.Status) {
		return errors.Join(ErrConflict, err)
	}
	return validateRootRuntimeOwnership(root, state)
}

func (runner *Runner) finishPhysicalDispatchGrant(ctx context.Context, grant Item, boundary string) error {
	// The caller may have disconnected while the physical Feature returned.
	settlementCtx, stopSettlement := cancellationSettlementContext(ctx)
	defer stopSettlement()
	now := runner.clock.Now().UTC()
	payload, err := json.Marshal(struct {
		Boundary string `json:"boundary"`
	}{Boundary: boundary})
	if err != nil {
		return err
	}
	_, _, err = runner.store.AppendItem(settlementCtx, Item{
		ID: stableID("hdispatchdone", grant.ID), TurnID: grant.TurnID, InvocationID: grant.InvocationID, RunID: grant.RunID,
		Kind: ItemDiagnostic, Status: ItemCompleted, ParentItemID: grant.ID, Payload: payload, CreatedAt: now, UpdatedAt: now,
	})
	return errors.Join(err, settlementCtx.Err())
}
