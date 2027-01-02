package harness

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/plugin"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/runrelation"
)

// Subtask is a product projection of a durable execution relation, folded by
// delegation identity. It is delivered with the Turn, not a separate Run feed.
type Subtask struct {
	ID             string             `json:"id"`
	RunID          string             `json:"runID,omitempty"`
	ParentRunID    string             `json:"-"`
	ParentID       string             `json:"parentID,omitempty"`
	Kind           string             `json:"kind"`
	MemberID       string             `json:"memberID,omitempty"`
	MemberRevision string             `json:"memberRevision,omitempty"`
	Goal           string             `json:"goal"`
	Model          string             `json:"model,omitempty"`
	Status         string             `json:"status"`
	StartedAt      *time.Time         `json:"startedAt,omitempty"`
	UpdatedAt      *time.Time         `json:"updatedAt,omitempty"`
	EndedAt        *time.Time         `json:"endedAt,omitempty"`
	Budget         *budget.LedgerView `json:"budget,omitempty"`
	UsageKnown     bool               `json:"usageKnown"`
	Result         json.RawMessage    `json:"result,omitempty"`
	ErrorCode      string             `json:"errorCode,omitempty"`
	ErrorDetail    string             `json:"errorDetail,omitempty"`
	Approval       *SubtaskApproval   `json:"approval,omitempty"`
	CancelStatus   string             `json:"cancelStatus,omitempty"`
	CancelError    string             `json:"cancelError,omitempty"`
	CancelAttempt  uint64             `json:"cancelAttempt,omitempty"`
}

type SubtaskApproval struct {
	CheckpointID string          `json:"checkpointID"`
	ToolCallID   string          `json:"toolCallID"`
	ToolKey      string          `json:"toolKey"`
	ToolName     string          `json:"toolName"`
	Arguments    json.RawMessage `json:"arguments"`
}

func (runner *Runner) loadSubtasks(ctx context.Context, turn Turn, items []Item, ledger *budget.Ledger) ([]Subtask, error) {
	invocations, err := runner.store.ListInvocations(ctx, turn.ID)
	if err != nil {
		return nil, err
	}
	byRun := map[string]Subtask{}
	for _, item := range items {
		if item.Kind != ItemDelegation {
			continue
		}
		var payload delegationItemPayload
		if err = json.Unmarshal(item.Payload, &payload); err != nil {
			return nil, err
		}
		parentRunID := payload.ParentRunID
		for _, invocation := range invocations {
			if invocation.ID == item.InvocationID {
				parentRunID = invocation.ExecutionRefID
			}
		}
		value := Subtask{ID: payload.DelegationID, RunID: payload.ChildRunID, ParentRunID: parentRunID, Kind: "delegation",
			MemberID: payload.MemberID, MemberRevision: payload.MemberRevision,
			Goal: payload.Goal, Status: string(payload.Status), Result: append(json.RawMessage(nil), payload.Result...)}
		if existing, ok := byRun[value.RunID]; ok {
			value.MemberID, value.MemberRevision = existing.MemberID, existing.MemberRevision
		}
		if payload.Execution != nil {
			value.Model = payload.Execution.Model
		}
		byRun[value.RunID] = value
	}
	if err = runner.addRelatedSubtasks(ctx, invocations, byRun); err != nil {
		return nil, err
	}
	result := make([]Subtask, 0, len(byRun))
	for _, value := range byRun {
		if parent, exists := byRun[value.ParentRunID]; exists {
			value.ParentID = parent.ID
		}
		projected, projectErr := runner.materializeSubtask(ctx, value, ledger)
		if projectErr != nil {
			return nil, projectErr
		}
		projected = mergeSubtaskCancellation(projected, items)
		result = append(result, projected)
	}
	slices.SortFunc(result, func(left, right Subtask) int {
		if left.StartedAt != nil && right.StartedAt != nil {
			if compared := left.StartedAt.Compare(*right.StartedAt); compared != 0 {
				return compared
			}
		}
		return strings.Compare(left.ID, right.ID)
	})
	return result, nil
}

func (runner *Runner) addRelatedSubtasks(ctx context.Context, invocations []Invocation, tasks map[string]Subtask) error {
	if runner.relationReader == nil {
		return nil
	}
	queue := []string{}
	for _, invocation := range invocations {
		if invocation.ExecutionRefID != "" {
			queue = append(queue, invocation.ExecutionRefID)
		}
	}
	seen := map[string]bool{}
	for len(queue) != 0 {
		runID := queue[0]
		queue = queue[1:]
		if seen[runID] {
			continue
		}
		seen[runID] = true
		relations, err := runner.relationReader.ListChildren(ctx, runID)
		if err != nil {
			return err
		}
		for _, relation := range relations {
			if _, exists := tasks[relation.ChildRunID]; !exists {
				tasks[relation.ChildRunID] = Subtask{ID: stableID("hsub", relation.ChildRunID), RunID: relation.ChildRunID,
					ParentRunID: relation.ParentRunID, Kind: string(relation.Kind), Status: "queued", StartedAt: &relation.CreatedAt}
			}
			queue = append(queue, relation.ChildRunID)
		}
	}
	return nil
}

func (runner *Runner) materializeSubtask(ctx context.Context, value Subtask, ledger *budget.Ledger) (Subtask, error) {
	snapshot, _, err := runner.delegationObservation(ctx, value.RunID)
	if errors.Is(err, kernel.ErrNotFound) || errors.Is(err, ErrHandoffCancellationUnverified) {
		return value, nil
	}
	if err != nil {
		return value, err
	}
	value.Status = string(snapshot.Run.Status)
	value.Goal = snapshot.Run.Goal
	value.StartedAt, value.UpdatedAt = &snapshot.Run.CreatedAt, &snapshot.Run.UpdatedAt
	value.ErrorCode, value.ErrorDetail = snapshot.Run.ErrorCode, snapshot.Run.ErrorDetail
	if terminalRuntimeStatus(snapshot.Run.Status) {
		value.EndedAt = &snapshot.Run.UpdatedAt
	}
	if snapshot.Result != nil {
		value.Result = append(json.RawMessage(nil), snapshot.Result.Content...)
	}
	if snapshot.Run.Status != kernel.RunStatusCancelled {
		if view, viewErr := agent.ViewState(snapshot); viewErr == nil {
			value.Model = view.Model
			value.UsageKnown = ledger != nil
		}
	}
	if ledger != nil {
		if _, exists := ledger.Runs[value.RunID]; exists {
			view := ledger.View(value.RunID)
			value.Budget = &view
			if view.WaitingRuns > 0 && snapshot.Run.Status == kernel.RunStatusRunning {
				value.Status = "waiting_budget"
			}
		}
	}
	approval, waiting, err := approvalRequestFromSnapshot(snapshot)
	if err != nil {
		return value, err
	}
	if waiting {
		value.Approval = &SubtaskApproval{CheckpointID: approval.CheckpointID, ToolCallID: approval.ToolCallID,
			ToolKey: approval.ToolKey, ToolName: approval.ToolName, Arguments: append(json.RawMessage(nil), approval.Arguments...)}
	}
	return value, nil
}

func mergeSubtaskCancellation(value Subtask, items []Item) Subtask {
	for index := len(items) - 1; index >= 0; index-- {
		if items[index].Kind != ItemSubtask {
			continue
		}
		var previous Subtask
		if json.Unmarshal(items[index].Payload, &previous) != nil || previous.ID != value.ID {
			continue
		}
		value.CancelStatus, value.CancelError = previous.CancelStatus, previous.CancelError
		value.CancelAttempt = previous.CancelAttempt
		if value.Status == "queued" && previous.Status == "cancelled" && previous.CancelStatus == "confirmed" {
			value.Status = previous.Status
		}
		break
	}
	// A terminal parent Run is not a receipt for its entire subtree.
	// Preserve the explicit cancellation outcome, including unknown cleanup.
	return value
}

func (runner *Runner) recordSubtaskItem(ctx context.Context, turnID string, task Subtask) error {
	raw, err := json.Marshal(task)
	if err != nil {
		return err
	}
	status := ItemStarted
	switch task.Status {
	case "completed":
		status = ItemCompleted
	case "failed":
		status = ItemFailed
	case "cancelled":
		status = ItemCancelled
	case "waiting_budget", "waiting_input", "paused_budget", "paused_user", "queued":
		status = ItemWaiting
	}
	now := runner.clock.Now().UTC()
	_, err = appendItemFact(ctx, runner.store, runner.turnFeed, Item{ID: stableID("hsubitem", turnID, task.ID, hashInvocationBytes(raw)),
		TurnID: turnID, Kind: ItemSubtask, Status: status, RunID: task.RunID, Payload: raw, CreatedAt: now, UpdatedAt: now})
	return err
}

func (runner *Runner) syncSubtaskItems(ctx context.Context, turn Turn) error {
	items, err := listAllItems(ctx, runner.store, turn.ID)
	if err != nil {
		return err
	}
	ledger, err := runner.loadTurnBudget(ctx, turn)
	if err != nil {
		return err
	}
	if ledger != nil {
		if err = runner.budgets.project(ctx, *ledger); err != nil {
			return err
		}
	}
	tasks, err := runner.loadSubtasks(ctx, turn, items, ledger)
	if err != nil {
		return err
	}
	for _, task := range tasks {
		if err = runner.recordSubtaskItem(ctx, turn.ID, task); err != nil {
			return err
		}
	}
	return nil
}

func (runner *Runner) findSubtask(ctx context.Context, turnID, taskID string) (Turn, Subtask, error) {
	turn, err := loadVerifiedTurn(ctx, runner.store, strings.TrimSpace(turnID))
	if err != nil {
		return Turn{}, Subtask{}, err
	}
	items, err := listAllItems(ctx, runner.store, turn.ID)
	if err != nil {
		return turn, Subtask{}, err
	}
	tasks, err := runner.loadSubtasks(ctx, turn, items, nil)
	if err != nil {
		return turn, Subtask{}, err
	}
	for _, task := range tasks {
		if task.ID == taskID {
			return turn, task, nil
		}
	}
	return turn, Subtask{}, ErrNotFound
}

// CancelSubtask sends the command to the original child Invocation.
func (runner *Runner) CancelSubtask(ctx context.Context, turnID, taskID, reason string) (Snapshot, error) {
	turn, task, err := runner.findSubtask(ctx, turnID, taskID)
	if err != nil {
		return Snapshot{}, err
	}
	if task.Kind != string(runrelation.KindDelegation) {
		return Snapshot{}, ErrConflict
	}
	owner, err := verifiedRunInvocation(ctx, runner.store, task.RunID)
	if errors.Is(err, ErrNotFound) {
		// The immutable Started Item can commit before its Invocation. Recover
		// that same product selection so cancellation can use the usual Run
		// creation decision without dispatching the child.
		itemID := stableID("hid", turn.ID, task.ID, string(ItemStarted))
		item, e := runner.store.GetItem(ctx, itemID)
		if e != nil {
			return Snapshot{}, errors.Join(ErrConflict, e)
		}
		var payload delegationItemPayload
		if item.ID != itemID || item.TurnID != turn.ID || item.RunID != task.RunID || item.Seq == 0 ||
			item.Kind != ItemDelegation || item.Status != ItemStarted ||
			!decodeTypedAuthorityJSON(item.Payload, &payload) || payload.Execution == nil ||
			payload.DelegationID != task.ID || !matchesDelegationPayload(payload, *payload.Execution, task.ParentRunID) {
			return Snapshot{}, ErrConflict
		}
		parent, e := verifiedRunInvocation(ctx, runner.store, task.ParentRunID)
		if e != nil || parent.ID != item.InvocationID || parent.TurnID != turn.ID {
			return Snapshot{}, errors.Join(ErrConflict, e)
		}
		if e = runner.prepareHandoffChild(ctx, turn, parent, *payload.Execution, item.ID); e != nil {
			return Snapshot{}, e
		}
		owner, err = verifiedRunInvocation(ctx, runner.store, task.RunID)
	}
	if err != nil || owner.TurnID != turn.ID {
		return Snapshot{}, errors.Join(ErrConflict, err)
	}
	task.CancelAttempt++
	snapshot, err := runner.CancelInvocation(ctx, owner.ID, reason)
	if errors.Is(err, ErrConflict) && !errors.Is(err, ErrCancellationOutcomeUnknown) {
		return snapshot, err
	}
	if err != nil {
		task.CancelStatus, task.CancelError = "failed", err.Error()
	} else {
		observed, readErr := runner.store.GetInvocation(ctx, owner.ID)
		if readErr != nil || !sameFrozenInvocationAuthority(owner, observed) || !terminalInvocationStatus(observed.Status) {
			return Snapshot{}, errors.Join(ErrRuntimeCancellationUnverified, readErr)
		}
		task.Status, task.CancelStatus, task.CancelError = string(observed.Status), "confirmed", ""
	}
	settleCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	err = errors.Join(err, runner.recordSubtaskItem(settleCtx, turn.ID, task))
	if err != nil {
		return snapshot, err
	}
	return runner.loadSnapshot(ctx, turn, nil)
}

// ResolveSubtaskApproval requires the exact checkpoint shown to the user, so an
// old approval action cannot authorize a newer Tool call after resumption.
func (runner *Runner) ResolveSubtaskApproval(ctx context.Context, turnID, taskID, checkpointID string, request ResolveApprovalRequest) (Snapshot, error) {
	turn, task, err := runner.findSubtask(ctx, turnID, taskID)
	if err != nil {
		return Snapshot{}, err
	}
	if task.Approval == nil || task.Approval.CheckpointID != checkpointID || terminalTurnStatus(turn.Status) {
		return Snapshot{}, ErrConflict
	}
	if err = runner.requireFrozenAdmission(ctx, turn); err != nil {
		return Snapshot{}, err
	}
	decision, err := pluginApprovalDecision(request.Decision)
	if err != nil {
		return Snapshot{}, err
	}
	snapshot, err := runner.runtime.Load(ctx, task.RunID)
	if err != nil {
		return Snapshot{}, err
	}
	if snapshot.Checkpoint == nil || snapshot.Checkpoint.ID != checkpointID {
		return Snapshot{}, ErrConflict
	}
	// A SubAgent approval is executable only through its original frozen
	// Child Invocation. Missing child ownership is an invalid pre-stable
	// execution, not permission to route physical approval through the root.
	invocation, err := runner.store.GetInvocationByExecutionRefID(ctx, task.RunID)
	if err != nil || invocation.ParentItemID == "" || invocation.ExecutionRefID != task.RunID || invocation.TurnID != turn.ID {
		return Snapshot{}, errors.Join(ErrConflict, err)
	}
	if err = runner.verifyNativeChild(ctx, invocation, snapshot); err != nil {
		return Snapshot{}, err
	}
	resolved, resolveErr := runner.resolveNativeApproval(ctx, turn, invocation, snapshot,
		plugin.ApprovalResponse{Decision: decision, Comment: strings.TrimSpace(request.Comment)})
	if resolveErr != nil {
		return Snapshot{}, resolveErr
	}
	return runner.syncChildInvocationSnapshot(ctx, turn, invocation, resolved)
}
