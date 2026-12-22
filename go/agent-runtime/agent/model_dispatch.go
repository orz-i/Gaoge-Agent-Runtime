package agent

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"time"

	runtimebudget "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/observability"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/plugin"
)

func (runner *Runner) executeModelInvocation(
	ctx context.Context, snapshot kernel.Snapshot, state runState, invocation ModelInvocation,
) (kernel.Snapshot, runState, error) {
	if invocation.Status == ModelInvocationCompleted {
		return snapshot, state, nil
	}
	if invocation.Status != ModelInvocationPending {
		return kernel.Snapshot{}, runState{}, ErrInvalidRequest
	}
	if invocation.DispatchAttempt != 0 {
		return snapshot, state, ErrModelOutcomeUnknown
	}
	if invocation.RetryAfter != nil && runner.clock.Now().Before(*invocation.RetryAfter) {
		return snapshot, state, ErrModelInvocationBusy
	}
	// A restart may reconstruct a Router with a different default provider.
	// The committed invocation must not silently cross that routing boundary.
	if !matchesFrozenProviderBinding(runner.model, invocation) {
		return snapshot, state, ErrProviderBindingMismatch
	}
	if err := runner.validatePendingModelToolDeclarations(ctx, snapshot, state, invocation); err != nil {
		return snapshot, state, err
	}
	attempt := invocation.ExecutionAttempt + 1
	started := observability.Event{
		Scope: observability.ScopeModelInvocation, Phase: observability.PhaseStarted,
		RunID: snapshot.Run.ID, RunKind: RunKind, Revision: snapshot.Run.Revision,
		Status: string(snapshot.Run.Status), OperationID: invocation.ID,
		Operation: "generate", Provider: invocation.Provider, Model: invocation.Model,
		Attempt: int(attempt), ObservedAt: runner.clock.Now().UTC(),
	}
	runner.recordTelemetry(ctx, started)
	runner.publish(ctx, snapshot.Run.ID, plugin.Event{
		Type: EventModelStarted, Message: invocation.ID, Revision: snapshot.Run.Revision, Status: string(snapshot.Run.Status),
	})
	authority := modelCompletionAuthority{
		named:   invocation.Provider != "" && invocation.BindingFingerprint != "",
		request: model.CloneRequest(invocation.Request),
		plan:    cloneSamplingPlan(invocation.SamplingPlan),
		duplicate: func(id string) bool {
			return duplicatePhysicalProviderResponseID(state, invocation, id)
		},
	}
	generateCtx := ctx
	ledgerID := ""
	if plan := invocation.SamplingPlan; plan != nil {
		ledgerID = plan.LedgerID
		if !plan.valid(invocation.Request) {
			return snapshot, state, ErrInvalidRequest
		}
	}
	if ledgerID != snapshot.Run.BudgetScopeID || (ledgerID != "" && runner.boundedBudget == nil) {
		return snapshot, state, runtimebudget.ErrLedgerConflict
	}
	if invocation.Purpose == ModelInvocationContextSummary {
		generateCtx = context.WithValue(ctx, contextSummaryModelKey{}, true)
	}
	atomicBudget := runner.modelBudget(invocation.SamplingPlan)
	response, err := runner.generateModelWithPolicyGuarded(generateCtx, model.CloneRequest(invocation.Request), snapshot.Run.DeadlineAt,
		func(dispatchCtx context.Context, candidate model.Request) error {
			// The original Run revision and lease are checked in the same
			// transaction that admits the Effect after Catalog and limiter waits.
			if err := runner.validatePendingModelToolDeclarations(dispatchCtx, snapshot, state, invocation); err != nil {
				return err
			}
			if !matchesProviderBindingForRequest(runner.model, invocation, candidate) {
				return ErrProviderBindingMismatch
			}
			var ledgerMutation *runtimebudget.LedgerMutation
			if atomicBudget != nil {
				var planErr error
				ledgerMutation, planErr = atomicBudget.planModelDispatch(dispatchCtx, invocation.Request, candidate, invocation.SamplingPlan)
				if planErr != nil {
					return planErr
				}
			}
			if err := runner.requireNativeAdmission(dispatchCtx, snapshot.Run); err != nil {
				return err
			}
			admitted := invocation
			if admitted.SamplingPlan == nil {
				plan, err := newPhysicalSamplingPlan(admitted.Request, candidate)
				if err != nil {
					return err
				}
				admitted.SamplingPlan = plan
			}
			admitted.ExecutionAttempt, admitted.DispatchAttempt = attempt, attempt
			admitted.RetryAfter = nil
			nextState := state
			nextState.ModelInvocations = slices.Clone(state.ModelInvocations)
			if !replaceLastModelInvocation(&nextState, admitted) {
				return ErrInvalidRequest
			}
			encoded, err := encodeState(nextState)
			if err != nil {
				return err
			}
			staged, err := runner.commitNativeTransition(dispatchCtx, snapshot, kernel.Mutation{
				Ledger: ledgerMutation,
				Status: kernel.RunStatusRunning, State: encoded, Checkpoint: snapshot.Checkpoint,
				Events: []kernel.EventDraft{{Type: "agent.model_invocation.dispatch_intent", Message: invocation.ID, Wakeup: true}},
			})
			if err != nil {
				return err
			}
			snapshot, state = staged, nextState
			invocation = admitted
			return nil
		},
		&authority,
	)
	if err == nil && response.Usage != nil && model.ValidUsage(response.Usage) && !model.ValidResponse(response) {
		err = model.NewResponseRejectedError(ErrInvalidModelResponse)
	}
	// Validate against the original receipt, not just another syntactically
	// valid ID. The same authority also fences downstream shared settlement.
	response, err = authority.validate(response, err)
	late := errors.Is(err, ErrModelLateResult)
	knownRejection := model.IsResponseRejectedError(err) && response.Usage != nil && model.ValidUsage(response.Usage)
	var denied modelPreDispatchDenied
	if errors.As(err, &denied) {
		// A failed admission ACK cannot authorize dispatch. Resume consults
		// the original Effect before deciding how this invocation can proceed.
		return snapshot, state, err
	}
	if err != nil && !late && !knownRejection {
		phase := observability.PhaseFailed
		errorCode := "provider_error"
		cause := errors.Join(ErrModelFailure, err)
		if ctxErr := ctx.Err(); ctxErr != nil {
			phase = observability.PhaseCancelled
			errorCode = "cancelled"
			cause = ctxErr
		} else if errors.Is(err, ErrModelTimeout) {
			errorCode = "timeout"
		} else if errors.Is(err, ErrModelPanic) {
			errorCode = "panic"
		} else if errors.Is(err, kernel.ErrDeadline) {
			errorCode = "deadline"
		}
		runner.finishModelTelemetry(ctx, started, snapshot.Run, phase, errorCode, nil)
		return snapshot, state, cause
	}
	if !knownRejection && !model.ValidResponse(response) {
		runner.finishModelTelemetry(ctx, started, snapshot.Run, observability.PhaseFailed, "invalid_response", nil)
		return snapshot, state, ErrInvalidModelResponse
	}
	var ledgerMutation *runtimebudget.LedgerMutation
	physicalResponse, physicalErr := response, err
	if late {
		physicalErr = nil
	}
	accounting, cancelAccounting := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancelAccounting()
	if atomicBudget != nil {
		var receiptErr, planErr error
		ledgerMutation, response, receiptErr, planErr = atomicBudget.planModelReceipt(accounting, invocation, physicalResponse, physicalErr)
		if planErr != nil {
			return snapshot, state, errors.Join(ErrModelOutcomeUnknown, fmt.Errorf("model receipt plan: %w", planErr))
		}
		response, err = authority.settle(response, receiptErr)
		knownRejection = model.IsResponseRejectedError(err) && response.Usage != nil && model.ValidUsage(response.Usage)
		if err != nil && !knownRejection {
			return snapshot, state, errors.Join(ErrModelOutcomeUnknown, fmt.Errorf("model receipt qualify: %w", err))
		}
	}
	// The accounting reducer has seen the original physical receipt,
	// including Hosted effects, before the common completion reducer
	// strips an unusable response's execution payload.
	invocation.CompletedAt = nil
	response = completeModelInvocation(&invocation, response, err, knownRejection, runner.clock.Now().UTC())
	if !replaceLastModelInvocation(&state, invocation) {
		return kernel.Snapshot{}, runState{}, ErrInvalidRequest
	}
	encoded, err := encodeState(state)
	if err != nil {
		return kernel.Snapshot{}, runState{}, err
	}
	mutation := kernel.Mutation{
		Ledger: ledgerMutation,
		Status: kernel.RunStatusRunning, State: encoded, Checkpoint: snapshot.Checkpoint,
		Events: []kernel.EventDraft{{
			Type: "agent.model_invocation.completed", Message: invocation.ID, Wakeup: true,
		}},
	}
	next, err := runner.recordModelReceipt(accounting, snapshot, mutation, invocation, response)
	// A competing Run may advance the shared ledger without changing this
	// Run's revision. Replan only the same already-returned physical receipt;
	// never retry the Provider, or change the qualified receipt on a stale CAS.
	for attempt := 0; atomicBudget != nil && errors.Is(err, runtimebudget.ErrLedgerConflict) && attempt < 7; attempt++ {
		replanned, receipt, receiptErr, planErr := atomicBudget.planModelReceipt(accounting, invocation, physicalResponse, physicalErr)
		if planErr != nil {
			err = errors.Join(err, fmt.Errorf("model receipt replan: %w", planErr))
			break
		}
		code := model.ClassifiedErrorCode(receiptErr)
		if model.IsResponseRejectedError(receiptErr) && code == "" {
			code = rejectedModelResponseCode
		}
		if !samePersistedModelResponse(response, receipt) || code != invocation.ErrorCode {
			err = errors.Join(err, ErrInvalidModelResponse)
			break
		}
		ledgerMutation, mutation.Ledger = replanned, replanned
		next, err = runner.recordModelReceipt(accounting, snapshot, mutation, invocation, response)
	}
	if err != nil {
		runner.finishModelTelemetry(ctx, started, snapshot.Run, observability.PhaseFailed, "receipt_persist_failed", &response)
		return snapshot, state, errors.Join(ErrModelOutcomeUnknown, fmt.Errorf("model receipt persist: %w", err))
	}
	if next.Run.Revision > snapshot.Run.Revision+1 {
		if decoded, decodeErr := decodeState(next.State); decodeErr == nil {
			state = decoded
		}
	}
	runner.finishModelTelemetry(ctx, started, next.Run, observability.PhaseCompleted, invocation.ErrorCode, &response)
	runner.publish(ctx, next.Run.ID, plugin.Event{
		Type: EventModelCompleted, Message: invocation.ID, Revision: next.Run.Revision, Status: string(next.Run.Status),
	})
	if invocation.Purpose != ModelInvocationContextSummary {
		runner.publishHostedToolReceipts(ctx, next, response.HostedToolCalls)
	}
	if ledgerMutation != nil {
		if projectErr := atomicBudget.ports.Project(accounting, ledgerMutation.Next()); projectErr != nil {
			// The original receipt and charge have already committed. The projection
			// cannot replace their result or grant another provider dispatch.
			return next, state, errors.Join(ErrModelOutcomeUnknown, fmt.Errorf("model receipt project: %w", projectErr))
		}
	}
	if late {
		return next, state, ErrModelLateResult
	}
	return next, state, nil
}

func (runner *Runner) delayModelRetry(
	ctx context.Context, snapshot kernel.Snapshot, state runState, invocation ModelInvocation,
) (kernel.Snapshot, error) {
	if invocation.DispatchAttempt != 0 {
		return snapshot, ErrModelOutcomeUnknown
	}
	delay := retryDelay(runner.execution.Model, int(invocation.ExecutionAttempt), invocation.ID)
	wakeupAt := runner.clock.Now().UTC().Add(delay)
	invocation.RetryAfter = &wakeupAt
	if !replaceLastModelInvocation(&state, invocation) {
		return snapshot, ErrInvalidRequest
	}
	encoded, err := encodeState(state)
	if err != nil {
		return snapshot, err
	}
	return runner.commitNativeTransition(ctx, snapshot, kernel.Mutation{Status: kernel.RunStatusRunning, State: encoded, Checkpoint: snapshot.Checkpoint,
		Events: []kernel.EventDraft{{Type: "agent.model_invocation.retryable", Message: invocation.ID, Wakeup: true, WakeupAt: &wakeupAt}}})
}

func (runner *Runner) generateModel(
	ctx context.Context, request model.Request, beforeProvider func(context.Context, model.Request) error,
	afterProvider ...*modelCompletionAuthority,
) (model.Response, error) {
	emit := func(event model.StreamEvent) error {
		if hidden, _ := ctx.Value(contextSummaryModelKey{}).(bool); hidden {
			return nil
		}
		runner.publishValue(ctx, request.RunID, plugin.Event{
			Type: EventModelDelta, Message: request.InvocationID, Delta: event.Delta,
		}, event)
		return nil
	}
	// All provider-visible instructions and Tool schemas were sealed before
	// persisting the ModelInvocation. No late message/schema rewrite is permitted.
	frozen := model.CloneRequest(request)
	var completion *modelCompletionAuthority
	var plan *SamplingPlan
	if len(afterProvider) != 0 {
		completion = afterProvider[0]
		if completion != nil {
			plan = completion.plan
		}
	}
	terminal := func(callCtx context.Context, candidate model.Request, sink model.StreamSink) (model.Response, error) {
		candidate = model.CloneRequest(candidate)
		if !validDispatchModelRequest(frozen, candidate) ||
			(plan != nil && !reflect.DeepEqual(plan.request(frozen), candidate)) {
			return model.Response{}, modelPreDispatchDenied{cause: ErrInvalidRequest}
		}
		if beforeProvider != nil {
			// The final chance to reject an expired or stolen invocation claim
			// is after the fixed admission stages and before physical Provider dispatch.
			if err := beforeProvider(callCtx, candidate); err != nil {
				// This is an execution admission rejection, not a Provider
				// failure. The caller must not terminalize a recoverable Run.
				return model.Response{}, modelPreDispatchDenied{cause: err}
			}
		}
		response, err := runner.generateProviderModel(callCtx, candidate, sink)
		if completion != nil {
			return completion.record(response, err)
		}
		return response, err
	}
	if plan != nil {
		request = plan.request(frozen)
	}
	return terminal(ctx, request, emit)
}

func (runner *Runner) generateProviderModel(
	ctx context.Context, request model.Request, emit model.StreamSink,
) (model.Response, error) {
	streaming, ok := runner.model.(model.StreamingClient)
	if !ok {
		return runner.model.Generate(ctx, request)
	}
	var streamMu sync.Mutex
	var streamClosed bool
	var responseID string
	var streamIdentityConflict bool
	var usage *model.Usage
	response, err := streaming.GenerateStream(ctx, request, func(event model.StreamEvent) error {
		streamMu.Lock()
		defer streamMu.Unlock()
		if streamClosed {
			return ErrInvalidModelResponse
		}
		if event.ResponseID != "" {
			// Preserve exact physical evidence rather than normalizing an
			// invalid ID into an apparently valid durable completion.
			if responseID != "" && responseID != event.ResponseID {
				// A faulty custom StreamingClient may ignore callback errors.
				// Retain this contradiction through its final return anyway.
				streamIdentityConflict = true
				return ErrInvalidModelResponse
			}
			responseID = event.ResponseID
		}
		if event.Usage != nil {
			usage = model.CloneUsage(event.Usage)
		}
		if emit == nil {
			return nil
		}
		return emit(event)
	})
	streamMu.Lock()
	defer streamMu.Unlock()
	streamClosed = true
	if streamIdentityConflict {
		return model.Response{}, ErrInvalidModelResponse
	}
	// A known rejected completion carries the same physical receipt
	// obligation as success. Check contradictions before the error return.
	if response.ResponseID != "" && responseID != "" && response.ResponseID != responseID {
		return model.Response{}, ErrInvalidModelResponse
	}
	if err != nil {
		// Stream observations are not an authoritative rejected receipt.
		// A typed rejection must supply its own final ID and Usage.
		return response, err
	}
	if response.ResponseID == "" {
		response.ResponseID = responseID
	}
	if response.Usage == nil {
		response.Usage = usage
	}
	return response, err
}
