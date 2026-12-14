package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	runtimebudget "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

func agentWakeupAt(now time.Time) *time.Time {
	wakeupAt := now.UTC().Add(autonomousWakeupDelay)
	return &wakeupAt
}

// commitRunningStep schedules the next autonomous step in the same commit as
// the state change. Each step chooses whether to carry its checkpoint forward.
func (runner *Runner) commitRunningStep(ctx context.Context, snapshot kernel.Snapshot, state runState,
	checkpoint *kernel.Checkpoint, ledger *runtimebudget.LedgerMutation, eventType, message string,
) (kernel.Snapshot, error) {
	encoded, err := encodeState(state)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	return runner.commitNativeTransition(ctx, snapshot, kernel.Mutation{
		Status: kernel.RunStatusRunning, State: encoded, Checkpoint: checkpoint, Ledger: ledger,
		Events: []kernel.EventDraft{{Type: eventType, Message: message, Wakeup: true, WakeupAt: agentWakeupAt(runner.clock.Now())}},
	})
}

func (runner *Runner) drive(ctx context.Context, snapshot kernel.Snapshot) (kernel.Snapshot, error) {
	for snapshot.Run.Status == kernel.RunStatusRunning {
		// A bound lease can expire or be replaced between successive steps.
		if err := runner.runtime.RequireExecution(ctx, snapshot.Run.ID); err != nil {
			return snapshot, err
		}
		if err := runner.keepRunLeaseAlive(ctx); err != nil {
			return snapshot, err
		}
		next, done, err := runner.driveStep(ctx, snapshot)
		if err != nil || done {
			return next, err
		}
		snapshot = next
	}
	return snapshot, nil
}

func stopDrive(snapshot kernel.Snapshot, err error) (kernel.Snapshot, bool, error) {
	return snapshot, true, err
}

func continueDrive(snapshot kernel.Snapshot, err error) (kernel.Snapshot, bool, error) {
	return snapshot, err != nil, err
}

func (runner *Runner) driveStep(ctx context.Context, snapshot kernel.Snapshot) (kernel.Snapshot, bool, error) {
	state, err := decodeState(snapshot.State)
	if err != nil {
		return stopDrive(runner.fail(ctx, snapshot, runState{}, "agent.state_invalid", err))
	}
	if state.ExternalToolCancellation != nil {
		return snapshot, true, nil
	}
	if state.ToolAdmission != nil && state.ToolAdmission.Phase == toolAdmissionEvaluating {
		return snapshot, true, ErrApprovalRequired
	}
	if state.ToolDispatchID != "" {
		return snapshot, true, runner.unresolvedToolReturn(state)
	}
	pending, hasPending := nextPendingCall(state)
	if state.deferredToolCount() != 0 && (!hasPending || (state.ToolAdmission != nil && state.ToolAdmission.Phase != toolAdmissionAuthorized) || toolBatchAllowanceFull(state)) {
		return runner.activateDeferredChild(ctx, snapshot, state)
	}
	if len(state.PendingCalls) > 0 {
		unsent := hasPending && state.ToolAdmission != nil && state.ToolAdmission.Phase == toolAdmissionUnsent && state.ToolAdmission.matches(pending)
		if state.PauseRequest != nil && len(state.ToolReturns) == 0 && (unsent || snapshot.Run.Frontier == "") {
			return runner.pauseForUserRequest(ctx, snapshot, state)
		}
		if unsent {
			return stopDrive(runner.finishUnsentTool(ctx, snapshot, state, pending))
		}
		if state.Discovery != nil && state.Discovery.RunID != snapshot.Run.ID {
			if state.deferredToolCount() != 0 {
				return runner.activateDeferredChild(ctx, snapshot, state)
			}
			return stopDrive(runner.fail(ctx, snapshot, state, "agent.discovery_invalid", ErrToolDiscoveryInvalid))
		}
		definitions, _, catalogErr := runner.resolveSelectedTools(ctx, state.ToolKeys, state.Model, snapshot.Run.DeadlineAt)
		if catalogErr == nil {
			catalogErr = validateDiscoveryCatalog(state.Discovery, definitions)
		}
		if catalogErr != nil {
			if state.deferredToolCount() != 0 {
				return runner.activateDeferredChild(ctx, snapshot, state)
			}
			code := "agent.tool_invalid"
			if state.Discovery != nil {
				code = "agent.discovery_invalid"
			}
			return stopDrive(runner.fail(ctx, snapshot, state, code, catalogErr))
		}
		if (hasPending && state.toolReturn(pending.ID) != nil) || approvedPendingCall(snapshot, state) {
			return runner.executePending(ctx, snapshot)
		}
		if state.deferredToolCount() != 0 {
			if _, _, err := runner.preparePendingToolExecution(snapshot); err != nil {
				return runner.activateDeferredChild(ctx, snapshot, state)
			}
		}
		if state.PendingApproval != nil {
			return stopDrive(runner.fail(ctx, snapshot, state, "agent.approval_invalid", ErrApprovalRequired))
		}
		// A new Call cannot enter its approval policy before local admission.
		// Recovered or already approved Calls above retain their original path.
		if allowanceExhausted(state, "tool") {
			return runner.advanceCallAllowance(ctx, snapshot, state, "tool")
		}
		prepared, prepareErr := runner.preparePendingApproval(ctx, snapshot, state, definitions)
		if prepareErr != nil {
			if code, message, recoverable := tools.RecoverableCallErrorInfo(prepareErr); recoverable {
				return continueDrive(runner.recordRecoverableToolError(
					ctx, snapshot, state, code, message, tools.RecoverableCallErrorBlockedToolKeys(prepareErr), tools.RecoverableCallErrorAllowsCompletion(prepareErr),
				))
			}
			return prepared, true, prepareErr
		}
		// Approval admission may yield to the original physical frontier
		// without exposing a Checkpoint or sending the next Call.
		if prepared.Run.Status != kernel.RunStatusRunning {
			return prepared, true, nil
		}
		preparedState, err := decodeState(prepared.State)
		if err != nil {
			return prepared, true, err
		}
		if preparedState.ToolDispatchID != "" {
			return prepared, true, nil
		}
		return runner.executePending(ctx, prepared)
	}
	// Never pause or reprepare an already committed logical invocation.
	if _, active := activeModelInvocation(state); !active {
		if state.PauseRequest != nil && snapshot.Run.Frontier == "" {
			return runner.pauseForUserRequest(ctx, snapshot, state)
		}

		if len(state.PendingSteering) > 0 {
			return continueDrive(runner.commitSteering(ctx, snapshot, state, nil, kernel.EventDraft{Type: "agent.steering_flushed", Message: "Pending user steering applied at model boundary"}))
		}
		if state.Budget.Usage.LLMCalls >= state.Budget.Limits.MaxLLMCalls {
			return stopDrive(runner.fail(ctx, snapshot, state, "agent.llm_limit", ErrCallLimit))
		}
		if allowanceExhausted(state, "model") {
			return runner.advanceCallAllowance(ctx, snapshot, state, "model")
		}
		var applied bool
		snapshot, applied, err = runner.admitRunInputs(ctx, snapshot, state, nil)
		if err != nil || applied {
			return snapshot, err != nil, err
		}
	}
	snapshot, state, invocation, err := runner.ensureModelInvocation(ctx, snapshot, state)
	if err != nil {
		var rejection provenCandidateRejection
		if errors.As(err, &rejection) && runner.boundedContext != nil &&
			rejection.runID == snapshot.Run.ID && rejection.revision == snapshot.Run.Revision &&
			errors.Is(rejection.cause, runtimebudget.ErrExhausted) && rejection.code == sharedBudgetErrorCode(rejection.cause) {
			return stopDrive(runner.fail(ctx, snapshot, state, rejection.code, err))
		}
		if errors.Is(err, ErrToolDiscoveryDenied) || errors.Is(err, ErrToolDiscoveryInvalid) {
			return stopDrive(runner.fail(ctx, snapshot, state, "agent.discovery_invalid", err))
		}
		if code := model.ClassifiedErrorCode(err); code != "" && !model.IsRetryableError(err) {
			// A host's classified permanent preparation failure happens before
			// any intent or physical attempt. Commit the terminal cause so
			// supervising runs can observe it without spending model budget.
			return stopDrive(runner.fail(ctx, snapshot, state, code, err))
		}
		return snapshot, true, err
	}
	snapshot, state, err = runner.executeModelInvocation(ctx, snapshot, state, invocation)
	if err != nil {
		current, loadErr := runner.runtime.Load(ctx, snapshot.Run.ID)
		if loadErr == nil {
			currentState, decodeErr := decodeState(current.State)
			if decodeErr == nil {
				if active, ok := activeModelInvocation(currentState); ok && active.Status == ModelInvocationPending && active.DispatchAttempt != 0 {
					code := model.ClassifiedErrorCode(err)
					if code == "" {
						code = "agent.model_failed"
					}
					active.OutcomeErrorCode = code
					active.OutcomeErrorDetail = err.Error()
					if replaceLastModelInvocation(&currentState, *active) {
						if encoded, encodeErr := encodeState(currentState); encodeErr == nil {
							accounting := context.WithoutCancel(ctx)
							mutation := kernel.Mutation{Status: current.Run.Status, State: encoded, Checkpoint: current.Checkpoint, ErrorCode: code, ErrorDetail: err.Error()}
							a := runner.modelBudget(active.SamplingPlan)
							var diagnoseErr error
							if a != nil {
								mutation.Ledger, diagnoseErr = a.planModelSuspend(accounting, *active)
							}
							if diagnoseErr == nil {
								var diagnosed kernel.Snapshot
								diagnosed, diagnoseErr = runner.commitNativeTransition(accounting, current, mutation)
								if diagnoseErr == nil {
									current = diagnosed
									if mutation.Ledger != nil {
										diagnoseErr = a.ports.Project(accounting, mutation.Ledger.Next())
									}
								}
							}
							err = errors.Join(err, diagnoseErr)
						}
					}
					return current, true, errors.Join(ErrModelOutcomeUnknown, err)
				}
			}
		}
		if errors.Is(err, ErrModelOutcomeUnknown) {
			return snapshot, true, err
		}
		if errors.Is(err, ErrToolDiscoveryDenied) || errors.Is(err, ErrToolDiscoveryInvalid) {
			return stopDrive(runner.fail(ctx, snapshot, state, "agent.discovery_invalid", err))
		}
		var denied modelPreDispatchDenied
		if errors.As(err, &denied) && errors.Is(denied.cause, ErrInvalidRequest) {
			// A broken, frozen request cannot become valid on retry: report
			// the permanent Host protocol violation as a terminal Run error.
			return stopDrive(runner.fail(ctx, snapshot, state, "agent.model_dispatch_invalid", err))
		}
		if errors.Is(err, runtimebudget.ErrExhausted) {
			return stopDrive(runner.fail(ctx, snapshot, state, sharedBudgetErrorCode(err), err))
		}
		if errors.Is(err, kernel.ErrDeadline) {
			return stopDrive(runner.fail(ctx, snapshot, state, "agent.deadline_exceeded", errors.Join(kernel.ErrDeadline, err)))
		}
		if model.IsRetryableError(err) {
			invocation.ExecutionAttempt++
			if int(invocation.ExecutionAttempt) >= runner.execution.Model.MaxAttempts {
				code := model.ClassifiedErrorCode(err)
				if code == "" {
					code = "agent.model_retry_exhausted"
				}
				return stopDrive(runner.fail(ctx, snapshot, state, code, errors.Join(ErrModelFailure, err)))
			}
			delayed, delayErr := runner.delayModelRetry(ctx, snapshot, state, invocation)
			return delayed, true, errors.Join(err, delayErr)
		}
		if errors.Is(err, ErrModelFailure) || errors.Is(err, ErrInvalidModelResponse) {
			code := model.ClassifiedErrorCode(err)
			if code == "" {
				code = "agent.model_failed"
			}
			return stopDrive(runner.fail(ctx, snapshot, state, code, err))
		}
		return snapshot, true, err
	}
	return runner.consumeCompletedModel(ctx, snapshot, state)
}

// consumeCompletedModel processes exactly one persisted model receipt; it
// never calls a provider. The ordinary drive and the expired receipt-only
// path share this reducer, but the latter excludes Host-dependent branches.
func (runner *Runner) consumeCompletedModel(ctx context.Context, snapshot kernel.Snapshot, state runState) (kernel.Snapshot, bool, error) {
	invocation, ok := activeModelInvocation(state)
	if !ok || invocation.Status != ModelInvocationCompleted {
		return stopDrive(runner.fail(ctx, snapshot, state, "agent.model_invocation_invalid", ErrInvalidRequest))
	}
	if invocation.SamplingPlan == nil || invocation.SamplingPlan.LedgerID != snapshot.Run.BudgetScopeID {
		return snapshot, true, errors.Join(ErrModelOutcomeUnknown, runtimebudget.ErrLedgerConflict)
	}
	receipt, err := runner.originalModelReceipt(ctx, snapshot.Run.ID, *invocation)
	if err != nil {
		return snapshot, true, err
	}
	if err = runner.requireSettledModelQualification(ctx, *invocation, receipt); err != nil {
		return snapshot, true, err
	}
	if err := runner.requireReceiptConsumption(ctx, snapshot.Run.ID, snapshot.Run.BudgetScopeID); err != nil {
		// Preserve the exact committed receipt and its charge. A refused
		// local consumption neither resends nor terminalizes the Run.
		return snapshot, true, err
	}
	consumed, ok := consumeLastModelInvocation(&state, runner.clock.Now())
	if !ok {
		return stopDrive(runner.fail(ctx, snapshot, state, "agent.model_invocation_invalid", ErrInvalidRequest))
	}
	budgetDimension, budgetErr := chargeConsumedModelUsage(&state, receipt.Usage)
	if budgetErr != nil {
		return stopDrive(runner.fail(ctx, snapshot, state, "agent.usage_invalid", budgetErr))
	}
	if budgetDimension != "" {
		return stopDrive(runner.fail(
			ctx, snapshot, state, "agent."+string(budgetDimension)+"_budget",
			fmt.Errorf("%w: %s", ErrBudgetExceeded, budgetDimension),
		))
	}
	if consumed.Purpose == ModelInvocationContextSummary {
		return continueDrive(runner.consumeContextSummary(ctx, snapshot, state, consumed, receipt))
	}
	response := receipt
	// User-visible consumption retains the existing whitespace normalization;
	// the original durable receipt itself is never rewritten.
	response.Content = strings.TrimSpace(response.Content)
	if consumed.ErrorCode != "" {
		if consumed.ErrorCode != rejectedModelResponseCode {
			return stopDrive(runner.fail(ctx, snapshot, state, consumed.ErrorCode, ErrModelFailure))
		}
		return continueDrive(runner.correctCompletion(ctx, snapshot, state, model.Response{}, CompletionCorrection{
			Code: consumed.ErrorCode, Message: "the completed model response violated the declared response or tool contract",
		}))
	}
	if state.CompletionRepair && (response.Continue || len(response.ToolCalls) != 0 || len(response.HostedToolCalls) != 0 || response.Content == "" && len(response.Artifacts) == 0) {
		return stopDrive(runner.fail(ctx, snapshot, state, "agent.completion_repair_exhausted", ErrInvalidModelResponse))
	}
	if response.Refused && state.OutputContract != nil {
		return stopDrive(runner.fail(ctx, snapshot, state, "agent.output_refused", ErrOutputRefused))
	}
	if response.Continue {
		return stopDrive(runner.continueModel(ctx, snapshot, state, response))
	}
	if len(response.ToolCalls) == 0 {
		if state.PauseRequest == nil {
			updated, changed, inputErr := runner.admitRunInputs(ctx, snapshot, state, &response)
			if inputErr != nil || changed {
				return updated, inputErr != nil, inputErr
			}
		}
		if missing := missingRequiredToolKeys(state); len(missing) != 0 {
			if state.CompletionRepair {
				return stopDrive(runner.fail(ctx, snapshot, state, "agent.completion_repair_exhausted", ErrInvalidModelResponse))
			}
			return continueDrive(runner.correctRequiredToolCompletion(ctx, snapshot, state, missing))
		}
		structuredCorrection, structuredErr := structuredOutputCorrection(state.OutputContract, response)
		if structuredErr != nil {
			return stopDrive(runner.fail(ctx, snapshot, state, "agent.output_refused", structuredErr))
		}
		if completionCorrectionRequired(structuredCorrection) {
			return continueDrive(runner.correctCompletion(ctx, snapshot, state, response, structuredCorrection))
		}
		correction, validationErr := runner.validateCompletion(ctx, snapshot.Run, response)
		if validationErr != nil {
			return stopDrive(runner.fail(ctx, snapshot, state, "agent.completion_validation_failed", validationErr))
		}
		if completionCorrectionRequired(correction) {
			return continueDrive(runner.correctCompletion(ctx, snapshot, state, response, correction))
		}
		return stopDrive(runner.complete(ctx, snapshot, state, response))
	}
	if state.Budget.Usage.ToolCalls+len(response.ToolCalls) > state.Budget.Limits.MaxToolCalls {
		return stopDrive(runner.fail(ctx, snapshot, state, "agent.tool_limit", ErrCallLimit))
	}
	definitions, catalogFingerprints := modelDefinitions(consumed)
	return continueDrive(runner.queueToolCalls(ctx, snapshot, state, definitions, catalogFingerprints, response))
}
