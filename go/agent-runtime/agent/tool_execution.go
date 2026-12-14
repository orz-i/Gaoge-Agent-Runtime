package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	runtimebudget "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/observability"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/plugin"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

func (runner *Runner) resolveSelectedTools(
	ctx context.Context, keys []string, modelName string, deadlineAt *time.Time,
) ([]tools.Definition, []model.HostedTool, error) {
	local := make([]tools.Definition, 0, len(keys))
	hosted := make([]model.HostedTool, 0, len(keys))
	seen := make(map[string]struct{}, len(keys))
	for _, rawKey := range keys {
		key := strings.TrimSpace(rawKey)
		if key == "" {
			return nil, nil, tools.ErrToolNotFound
		}
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		seen[key] = struct{}{}
		definition, hostedTool, err := runner.resolveSelectedTool(ctx, key, modelName, deadlineAt)
		if err != nil {
			return nil, nil, err
		}
		if definition != nil {
			local = append(local, *definition)
		} else {
			hosted = append(hosted, *hostedTool)
		}
	}
	return local, hosted, nil
}

func (runner *Runner) resolveSelectedTool(
	ctx context.Context, key string, modelName string, deadlineAt *time.Time,
) (*tools.Definition, *model.HostedTool, error) {
	if runner.catalog != nil {
		if definition, ok := runner.catalog.Resolve(key); ok {
			if err := tools.ValidateDefinition(definition); err != nil {
				return nil, nil, err
			}
			return &definition, nil, nil
		}
	}
	if runner.hostedTools == nil {
		return nil, nil, fmt.Errorf("%w: %s", tools.ErrToolNotFound, key)
	}
	resolved, ok, err := runner.resolveHostedToolWithPolicy(ctx, key, strings.TrimSpace(modelName), deadlineAt)
	if err != nil {
		return nil, nil, err
	}
	if !ok || strings.TrimSpace(resolved.Key) != key {
		return nil, nil, fmt.Errorf("%w: %s", tools.ErrToolNotFound, key)
	}
	resolved.Target = cloneRawJSON(resolved.Target)
	return nil, &resolved, nil
}

func (runner *Runner) queueToolCalls(
	ctx context.Context, snapshot kernel.Snapshot, state runState, definitions []tools.Definition,
	catalogFingerprints []string, response model.Response,
) (kernel.Snapshot, error) {
	calls := response.ToolCalls
	preparedCalls := make([]tools.Call, len(calls))
	seenCallIDs := make(map[string]struct{})
	for _, message := range state.Messages {
		for _, existing := range message.ToolCalls {
			if id := strings.TrimSpace(existing.ID); id != "" {
				seenCallIDs[id] = struct{}{}
			}
		}
	}
	for index, call := range calls {
		call.ToolKey = strings.TrimSpace(call.ToolKey)
		call.ID = strings.TrimSpace(call.ID)
		if call.ID == "" {
			callID, err := runner.runtime.NewID("toolcall")
			if err != nil {
				return kernel.Snapshot{}, err
			}
			call.ID = callID
		}
		if _, duplicate := seenCallIDs[call.ID]; duplicate {
			return runner.fail(ctx, snapshot, state, "agent.tool_invalid", tools.ErrInvalidCall)
		}
		seenCallIDs[call.ID] = struct{}{}
		definition, ok := selectedDefinition(definitions, call.ToolKey)
		if !ok || !json.Valid(call.Arguments) || definition.Terminal && index != len(calls)-1 ||
			call.ToolKey == ToolDiscoveryKey && len(calls) != 1 {
			return runner.fail(ctx, snapshot, state, "agent.tool_invalid", tools.ErrInvalidCall)
		}
		// Freeze the model-visible name with the call. Future discovery or
		// catalog changes must not alter the provider transcript on replay.
		call.Name = definition.Name
		preparedCalls[index] = tools.CloneCall(call)
	}
	catalogProof, err := pendingToolCatalogFromInvocation(definitions, catalogFingerprints, preparedCalls)
	if err != nil {
		return runner.fail(ctx, snapshot, state, "agent.tool_invalid", err)
	}
	state.Messages = append(state.Messages, model.Message{
		Role: model.RoleAssistant, Content: model.TextParts(strings.TrimSpace(response.Content)),
		ToolCalls: preparedCalls, ProviderReplay: model.CloneProviderReplay(response.ProviderReplay),
	})
	state.PendingCalls = cloneToolCalls(preparedCalls)
	state.PendingToolCatalog = catalogProof
	state.RequireToolCall = false
	next, err := runner.commitRunningStep(ctx, snapshot, state, snapshot.Checkpoint, nil, "tool.batch_requested", "Tool call batch requested")
	if err == nil {
		for _, call := range preparedCalls {
			runner.publishToolEvent(ctx, next, EventToolRequested, call)
		}
	}
	return next, err
}

func (runner *Runner) preparePendingApproval(
	ctx context.Context, snapshot kernel.Snapshot, state runState, definitions []tools.Definition,
) (kernel.Snapshot, error) {
	call, ok := nextPendingCall(state)
	if !ok {
		return runner.fail(ctx, snapshot, state, "agent.state_invalid", ErrInvalidRequest)
	}
	definition, ok := selectedDefinition(definitions, call.ToolKey)
	if !ok && call.ToolKey == ToolDiscoveryKey && state.Discovery != nil {
		definition, ok = tools.CloneDefinition(discoveryToolDefinition), true
	}
	if !ok {
		return runner.fail(ctx, snapshot, state, "agent.tool_invalid", tools.ErrInvalidCall)
	}
	if err := validatePendingToolDefinition(state, call, definition); err != nil {
		return runner.fail(ctx, snapshot, state, pendingToolCatalogErrorCode(state), err)
	}
	if err := tools.ValidateCall(definition, call); err != nil {
		return snapshot, err
	}
	if call.ToolKey == ToolDiscoveryKey {
		return snapshot, nil // SDK control Tool is read-only, never needs business approval
	}
	invocation := plugin.ToolInvocation{
		Run:        snapshot.Run,
		Definition: tools.CloneDefinition(definition),
		Request: tools.ExecutionRequest{
			RunID: snapshot.Run.ID,
			Call:  tools.CloneCall(call),
		},
	}
	if admission := state.ToolAdmission; admission != nil {
		if !admission.matches(call) || admission.Phase == toolAdmissionEvaluating {
			return snapshot, ErrApprovalRequired
		}
		if admission.authorized(call) {
			if admission.ApprovalDigest != "" && durableApprovalSource(snapshot, state, call) != admission.ApprovalDigest {
				return snapshot, ErrApprovalRequired
			}
			return snapshot, nil
		}
		if state.deferredToolCount() != 0 || state.ToolDispatchID != "" {
			return snapshot, ErrApprovalRequired
		}
	} else if runner.hasApprovalPolicies {
		// Persist evaluation intent before invoking any Host policy. Failure
		// to commit its actual decision cannot become fresh authorization on
		// a reconstructed Runner or after prior siblings are retired.
		state.ToolAdmission = newToolAdmission(call, toolAdmissionEvaluating)
		evaluating, err := runner.commitToolTransition(ctx, snapshot, state, snapshot.Checkpoint, kernel.RunStatusRunning, kernel.EventDraft{Type: "tool.authorization_started", Message: call.ID})
		if err != nil {
			return snapshot, err
		}
		snapshot = evaluating
		invocation.Run = snapshot.Run
		required, err := runner.approvalPolicies.RequiresApproval(ctx, invocation)
		if err != nil {
			// Evaluating is an unresolved authorization obligation. No
			// successor may reinterpret the error as a permissive result.
			return runner.fail(ctx, snapshot, state, "agent.approval_policy_failed", err)
		}
		if required {
			state.ToolAdmission = newToolAdmission(call, toolAdmissionRequired)
			if state.deferredToolCount() != 0 {
				yielded, _, err := runner.activateDeferredChild(ctx, snapshot, state)
				return yielded, err
			}
		} else {
			state.ToolAdmission = newToolAdmission(call, toolAdmissionAuthorized)
			state.ToolAdmission.ApprovalDigest = approvalSourceDigest(invocation.Request, nil)
			if !validBindingFingerprint(state.ToolAdmission.ApprovalDigest) {
				return snapshot, ErrApprovalRequired
			}
		}
		committed, err := runner.commitToolTransition(ctx, snapshot, state, snapshot.Checkpoint, kernel.RunStatusRunning, kernel.EventDraft{Type: "tool.authorization_committed", Message: call.ID, Wakeup: true, WakeupAt: agentWakeupAt(runner.clock.Now())})
		if err != nil {
			return snapshot, err
		}
		snapshot = committed
		if !required {
			return snapshot, nil
		}
	} else {
		return snapshot, nil // no Host approval policy was selected
	}
	if runner.approvals == nil {
		return runner.fail(ctx, snapshot, state, "agent.approval_unavailable", ErrApprovalRequired)
	}
	checkpoint, err := runner.approvals.PrepareToolApproval(call, definition)
	if err != nil {
		return runner.fail(ctx, snapshot, state, "agent.approval_invalid", err)
	}
	binding, err := newPendingToolApproval(checkpoint, call)
	if err != nil || checkpoint.Status != kernel.CheckpointPending {
		return runner.fail(ctx, snapshot, state, "agent.approval_invalid", ErrApprovalRequired)
	}
	state.PendingApproval = binding
	state.ToolAdmission = nil
	waiting, err := runner.commitToolTransition(ctx, snapshot, state, checkpoint, kernel.RunStatusWaitingInput, kernel.EventDraft{Type: "interaction.created", Message: "Tool approval required"})
	if err == nil {
		runner.publishRunEvent(ctx, waiting, EventRunWaitingInput, false)
		runner.publishValue(ctx, waiting.Run.ID, plugin.Event{
			Type: EventInteractionRequired, Revision: waiting.Run.Revision, Status: string(waiting.Run.Status),
		}, checkpoint)
	}
	return waiting, err
}

func (runner *Runner) executePending(ctx context.Context, snapshot kernel.Snapshot) (kernel.Snapshot, bool, error) {
	execution, failCode, err := runner.preparePendingToolExecution(snapshot)
	if err != nil {
		if _, _, recoverable := tools.RecoverableCallErrorInfo(err); recoverable {
			return runner.handlePendingToolExecutionError(ctx, snapshot, execution.state, err)
		}
		failed, failErr := runner.fail(ctx, snapshot, execution.state, failCode, err)
		return failed, false, failErr
	}
	if result, yielded, err, handled := runner.consumeRecoveredPending(ctx, snapshot, execution); handled {
		return result, yielded, err
	}
	if a := execution.state.ToolAdmission; a != nil && (!a.authorized(execution.call) || (a.ApprovalDigest != "" && durableApprovalSource(snapshot, execution.state, execution.call) != a.ApprovalDigest)) {
		return snapshot, true, ErrApprovalRequired
	}
	if allowanceExhausted(execution.state, "tool") {
		return runner.advanceCallAllowance(ctx, snapshot, execution.state, "tool")
	}
	if execution.call.ToolKey == ToolDiscoveryKey {
		return runner.searchPendingTool(ctx, snapshot, execution)
	}
	if execution.state.ToolDispatchID != "" {
		return snapshot, true, ErrToolOutcomeUnknown
	}
	if repeatedExplorationCall(execution.state, execution.call) {
		return runner.handlePendingToolExecutionError(ctx, snapshot, execution.state,
			tools.NewRecoverableCallErrorAllowCompletion("tool.exploration_repeat", "This read/search call already has two settled results. Use different arguments or finish with the available evidence.", tools.ErrInvalidCall))
	}
	// Local permission is part of admission, not an operation after a
	// durable dispatch marker or while occupying shared capacity.
	permit, permitErr := runner.acquireCallPermit(ctx, runner.toolLimiter, snapshot.Run.DeadlineAt)
	if permitErr != nil {
		return snapshot, true, permitErr
	}
	release := sync.OnceFunc(permit)
	defer release()
	// A long local queue wait must not admit capacity with a stale owner.
	if err := runner.keepRunLeaseAlive(ctx); err != nil {
		return snapshot, true, err
	}
	if err := runner.requireNativeAdmission(ctx, snapshot.Run); err != nil {
		return snapshot, true, err
	}
	return runner.executeNativeTool(ctx, snapshot, execution, release)
}

// consumeRecoveredPending cannot fall through to a physical Tool call.
func (runner *Runner) consumeRecoveredPending(ctx context.Context, snapshot kernel.Snapshot, execution pendingToolExecution) (kernel.Snapshot, bool, error, bool) {
	entry := execution.state.toolReturn(execution.call.ID)
	if entry == nil || entry.Wait != nil {
		return snapshot, false, nil, false
	}
	request := tools.ExecutionRequest{RunID: snapshot.Run.ID, Call: tools.CloneCall(execution.call)}
	effect, err := runner.loadOriginalToolEffect(ctx, snapshot, execution.state, request)
	if err != nil || effect.Phase != kernel.EffectRecorded {
		return snapshot, true, errors.Join(ErrToolReceiptMismatch, err), true
	}
	outcome, err := decodeToolOutcomeReceipt(effect.Outcome)
	if err != nil {
		return snapshot, true, errors.Join(ErrToolReceiptMismatch, err), true
	}
	refusal, err := outcome.terminalError(execution.call.ID)
	if err != nil {
		return snapshot, true, err, true
	}
	if err = runner.requireReceiptConsumption(ctx, snapshot.Run.ID, snapshot.Run.BudgetScopeID); err != nil {
		return snapshot, true, err, true
	}
	next, yielded, err := runner.persistToolReturn(ctx, snapshot, execution, outcome.Result, refusal)
	return next, yielded, err, true
}

type pendingToolExecution struct {
	state      runState
	call       tools.Call
	definition tools.Definition
	ledger     *runtimebudget.LedgerMutation // only for a pending physical return
}

func (runner *Runner) preparePendingToolExecution(snapshot kernel.Snapshot) (pendingToolExecution, string, error) {
	state, err := decodeState(snapshot.State)
	if err != nil {
		return pendingToolExecution{state: state}, "agent.state_invalid", ErrInvalidRequest
	}
	return runner.preparePendingToolFromState(snapshot, state)
}

func (runner *Runner) preparePendingToolFromState(snapshot kernel.Snapshot, state runState) (pendingToolExecution, string, error) {
	call, ok := nextPendingCall(state)
	if !ok {
		return pendingToolExecution{state: state}, "agent.state_invalid", ErrInvalidRequest
	}
	if runner.catalog == nil || runner.executor == nil {
		return pendingToolExecution{state: state}, "agent.tool_unavailable", ErrToolFailure
	}
	definition, ok := runner.catalog.Resolve(call.ToolKey)
	if call.ToolKey == ToolDiscoveryKey && state.Discovery != nil {
		definition, ok = tools.CloneDefinition(discoveryToolDefinition), true
	}
	if !ok {
		if state.Discovery != nil {
			return pendingToolExecution{state: state}, "agent.discovery_invalid", ErrToolDiscoveryDenied
		}
		return pendingToolExecution{state: state}, "agent.tool_invalid", tools.ErrToolNotFound
	}
	if state.Discovery != nil && call.ToolKey != ToolDiscoveryKey {
		if state.Discovery.RunID != snapshot.Run.ID {
			return pendingToolExecution{state: state}, "agent.discovery_invalid", ErrToolDiscoveryInvalid
		}
		if err := validateLoadedDiscoveryExecution(state.Discovery, call.ToolKey, definition); err != nil {
			return pendingToolExecution{state: state}, "agent.discovery_invalid", err
		}
	}
	if err := validatePendingToolDefinition(state, call, definition); err != nil {
		return pendingToolExecution{state: state}, pendingToolCatalogErrorCode(state), err
	}
	if err := tools.ValidateCall(definition, call); err != nil {
		return pendingToolExecution{state: state, call: call, definition: definition}, "agent.tool_invalid", err
	}
	if state.Budget.Usage.ToolCalls >= state.Budget.Limits.MaxToolCalls {
		return pendingToolExecution{state: state}, "agent.tool_limit", ErrCallLimit
	}
	return pendingToolExecution{state: state, call: call, definition: definition}, "", nil
}

func (runner *Runner) invokePendingTool(
	ctx context.Context, snapshot kernel.Snapshot, call tools.Call, definition tools.Definition,
	permit func(), dispatch func(context.Context) (kernel.Snapshot, error),
) (tools.ExecutionResult, bool, error) {
	startedAt := runner.clock.Now().UTC()
	runner.recordTelemetry(ctx, observability.Event{
		Scope: observability.ScopeToolInvocation, Phase: observability.PhaseStarted,
		RunID: snapshot.Run.ID, RunKind: RunKind, Revision: snapshot.Run.Revision,
		Status: string(snapshot.Run.Status), OperationID: call.ID, Operation: definition.Key,
		ObservedAt: startedAt,
	})
	runner.publishToolEvent(ctx, snapshot, EventToolStarted, call)
	executionRequest := tools.ExecutionRequest{RunID: snapshot.Run.ID, Call: tools.CloneCall(call)}
	invocation := plugin.ToolInvocation{
		Run: snapshot.Run, Definition: tools.CloneDefinition(definition), Request: executionRequest,
	}
	entered := false
	result, attempt, err := runner.executeToolWithPermit(ctx, call.ID, snapshot.Run.DeadlineAt, permit, func(callCtx context.Context) (tools.ExecutionResult, error) {
		if err := callCtx.Err(); err != nil {
			return tools.ExecutionResult{}, err
		}
		if !entered {
			staged, stageErr := dispatch(callCtx)
			if stageErr != nil {
				return tools.ExecutionResult{}, stageErr
			}
			snapshot = staged
			invocation.Run = staged.Run
		}

		if err := runner.requireNativeAdmission(callCtx, snapshot.Run); err != nil {
			return tools.ExecutionResult{}, err
		}
		return runner.invokeProjectedTool(callCtx, invocation, func(nextCtx context.Context) (tools.ExecutionResult, error) {
			if err := runner.requireNativeAdmission(nextCtx, snapshot.Run); err != nil {
				return tools.ExecutionResult{}, err
			}
			entered = true
			return runner.executor.Execute(nextCtx, executionRequest)
		})
	})
	endedAt := runner.clock.Now().UTC()
	phase := observability.PhaseCompleted
	errorCode := ""
	if err != nil {
		phase = observability.PhaseFailed
		errorCode = "tool_error"
		switch {
		case ctx.Err() != nil:
			phase = observability.PhaseCancelled
			errorCode = "cancelled"
		case errors.Is(err, ErrToolTimeout):
			errorCode = "timeout"
		case errors.Is(err, ErrToolPanic):
			errorCode = "panic"
		case errors.Is(err, kernel.ErrDeadline):
			errorCode = "deadline"
		}
	}
	runner.recordTelemetry(ctx, observability.Event{
		Scope: observability.ScopeToolInvocation, Phase: phase,
		RunID: snapshot.Run.ID, RunKind: RunKind, Revision: snapshot.Run.Revision,
		Status: string(snapshot.Run.Status), OperationID: call.ID, Operation: definition.Key,
		Attempt: attempt, ErrorCode: errorCode, ObservedAt: endedAt, Duration: endedAt.Sub(startedAt),
	})
	return result, entered, err
}

func (runner *Runner) handlePendingToolExecutionError(
	ctx context.Context, snapshot kernel.Snapshot, state runState, err error,
) (kernel.Snapshot, bool, error) {
	if code, message, recoverable := tools.RecoverableCallErrorInfo(err); recoverable {
		corrected, correctionErr := runner.recordRecoverableToolError(
			ctx, snapshot, state, code, message, tools.RecoverableCallErrorBlockedToolKeys(err), tools.RecoverableCallErrorAllowsCompletion(err),
		)
		return corrected, false, correctionErr
	}
	if errors.Is(err, runtimebudget.ErrExhausted) {
		failed, failErr := runner.fail(ctx, snapshot, state, sharedBudgetErrorCode(err), err)
		return failed, false, failErr
	}
	if errors.Is(err, kernel.ErrDeadline) {
		failed, failErr := runner.fail(ctx, snapshot, state, "agent.deadline_exceeded", errors.Join(kernel.ErrDeadline, err))
		return failed, false, failErr
	}
	failed, failErr := runner.fail(ctx, snapshot, state, "agent.tool_failed", errors.Join(ErrToolFailure, err))
	return failed, false, failErr
}

// persistToolReturn reduces a qualified original result, independent of
// whether it came from a local handler, delegated owner or staged receipt.
func (runner *Runner) persistToolReturn(ctx context.Context, snapshot kernel.Snapshot, execution pendingToolExecution, result tools.ExecutionResult, refusal error) (kernel.Snapshot, bool, error) {
	state := execution.state
	if tools.IsRetryableExecutionError(refusal) {
		if state.deferredToolCount() != 0 {
			return runner.activateDeferredChild(ctx, snapshot, state)
		}
		state.consumeToolCall(execution.call, string(result.Content), true)
		failed, err := runner.fail(ctx, snapshot, state, toolRetryExhausted, errors.Join(ErrToolFailure, refusal))
		return failed, false, err
	}
	if refusal != nil {
		return runner.handlePendingToolExecutionError(ctx, snapshot, state, refusal)
	}
	if result.Receipt.Disposition != tools.ReceiptDispositionPending {
		return runner.persistCompletedToolCall(ctx, snapshot, execution, result)
	}
	if result.Pending != nil && result.Pending.Kind != tools.PendingScheduled {
		return runner.persistToolWait(ctx, snapshot, state, result.Pending, execution.ledger)
	}
	next, err := runner.commitRunningStep(ctx, snapshot, state, snapshot.Checkpoint, execution.ledger, EventToolPending, tools.ReceiptDispositionPending)
	if err == nil {
		runner.publishToolEvent(ctx, next, EventToolPending, result.Receipt)
	}
	return next, true, err
}

func (runner *Runner) persistCompletedToolCall(
	ctx context.Context, snapshot kernel.Snapshot, execution pendingToolExecution,
	result tools.ExecutionResult,
) (kernel.Snapshot, bool, error) {
	state := execution.state
	state.consumeToolCall(execution.call, string(result.Content), true)
	if execution.definition.Terminal {
		if len(state.PendingCalls) != 0 {
			failed, failErr := runner.fail(ctx, snapshot, state, "agent.state_invalid", ErrInvalidRequest)
			return failed, false, failErr
		}
		completed, completeErr := runner.completeWithToolResult(ctx, snapshot, state, result)
		return completed, false, completeErr
	}
	next, err := runner.commitRunningStep(ctx, snapshot, state, nil, nil, EventToolCompleted, result.Receipt.Disposition)
	if err == nil {
		runner.publishToolEvent(ctx, next, EventToolCompleted, toolFeedCompletion{Receipt: result.Receipt, CallID: execution.call.ID, ToolKey: execution.call.ToolKey})
	}
	return next, false, err
}

func (runner *Runner) recordRecoverableToolError(
	ctx context.Context, snapshot kernel.Snapshot, state runState, code string, message string,
	blockedToolKeys []string, allowCompletion bool,
) (kernel.Snapshot, error) {
	call, ok := nextPendingCall(state)
	if !ok {
		return runner.fail(ctx, snapshot, state, "agent.state_invalid", ErrInvalidRequest)
	}
	content, err := json.Marshal(struct {
		OK        bool `json:"ok"`
		Retryable bool `json:"retryable"`
		Error     struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}{
		OK:        false,
		Retryable: !allowCompletion,
		Error: struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}{Code: strings.TrimSpace(code), Message: strings.TrimSpace(message)},
	})
	if err != nil {
		return runner.fail(ctx, snapshot, state, "agent.tool_error_invalid", err)
	}
	state.consumeToolCall(call, string(content), true)
	state.BlockedToolKeys = normalizedToolKeys(append(state.BlockedToolKeys, blockedToolKeys...))
	// A third consecutive recoverable failure (even with different Tool
	// arguments) has no productive Tool correction left. Other granted Tools
	// remain available, but the model must be allowed to report the evidence
	// gap instead of being forced into another Tool invocation.
	state.RequireToolCall = !allowCompletion && len(unproductiveToolKeys(state.Messages)) == 0
	if allowCompletion {
		state.Messages = withSystemGuidance(state.Messages,
			"The unavailable capability cannot be recovered by repeating the same Tool call. A truthful final answer reporting missing sources is allowed now; do not fabricate evidence or citations.")
	}
	next, err := runner.commitRunningStep(ctx, snapshot, state, nil, nil, "tool.correction_requested", strings.TrimSpace(code))
	if err == nil {
		runner.publishValue(ctx, next.Run.ID, plugin.Event{
			Type: EventToolCompleted, Message: strings.TrimSpace(code),
			Revision: next.Run.Revision, Status: string(next.Run.Status),
		}, call)
	}
	return next, err
}

func selectedDefinition(definitions []tools.Definition, key string) (tools.Definition, bool) {
	for _, definition := range definitions {
		if definition.Key == key {
			return definition, true
		}
	}
	return tools.Definition{}, false
}

func nextPendingCall(state runState) (tools.Call, bool) {
	if state.ToolDispatchID != "" {
		return state.pendingCall(state.ToolDispatchID)
	}
	for _, entry := range state.ToolReturns {
		if entry.Wait == nil {
			return state.pendingCall(entry.CallID)
		}
	}
	for _, call := range state.PendingCalls {
		if state.toolReturn(call.ID) == nil {
			return call, true
		}
	}
	return tools.Call{}, false
}

func remainingPendingCalls(state runState) []tools.Call {
	call, ok := nextPendingCall(state)
	if ok {
		for i, pending := range state.PendingCalls {
			if pending.ID == call.ID {
				return append(state.PendingCalls[:i:i], state.PendingCalls[i+1:]...)
			}
		}
	}
	return state.PendingCalls
}

func (state runState) pendingCall(id string) (tools.Call, bool) {
	for _, call := range state.PendingCalls {
		if call.ID == id {
			return call, true
		}
	}
	return tools.Call{}, false
}

// consumeToolCall is the sole business consumption of a pending Call.
func (state *runState) consumeToolCall(call tools.Call, content string, charged bool) {
	state.Messages = append(state.Messages, model.Message{Role: model.RoleTool, Content: model.TextParts(content), ToolCallID: call.ID})
	state.PendingCalls = remainingPendingCalls(*state)
	state.removeToolReturn(call.ID)
	state.clearToolDispatch(call.ID)
	delete(state.ToolRequeues, call.ID)
	state.PendingApproval = nil
	if charged {
		state.Budget.Usage.ToolCalls++
	}
}

func cloneToolCalls(values []tools.Call) []tools.Call {
	result := make([]tools.Call, len(values))
	for index, call := range values {
		result[index] = tools.CloneCall(call)
	}
	return result
}

func rejectedToolContent(comment string) string {
	encoded, err := json.Marshal(map[string]string{"status": "rejected", "comment": strings.TrimSpace(comment)})
	if err != nil {
		return `{"status":"rejected"}`
	}
	return string(encoded)
}
