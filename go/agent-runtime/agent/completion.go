package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	runtimebudget "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

func (runner *Runner) validateCompletion(
	ctx context.Context, run kernel.Run, response model.Response,
) (CompletionCorrection, error) {
	for _, policy := range runner.completionPolicies {
		correction, err := policy.ValidateCompletion(ctx, run, response)
		if err != nil {
			return CompletionCorrection{}, err
		}
		if !completionCorrectionRequired(correction) {
			continue
		}
		correction.Code = strings.TrimSpace(correction.Code)
		correction.Message = strings.TrimSpace(correction.Message)
		correction.BlockedToolKeys = normalizedToolKeys(correction.BlockedToolKeys)
		if correction.Code == "" || correction.Message == "" {
			return CompletionCorrection{}, ErrInvalidRequest
		}
		return correction, nil
	}
	return CompletionCorrection{}, nil
}

func completionCorrectionRequired(value CompletionCorrection) bool {
	return strings.TrimSpace(value.Code) != "" ||
		strings.TrimSpace(value.Message) != "" ||
		len(value.BlockedToolKeys) != 0
}

func (runner *Runner) correctCompletion(
	ctx context.Context, snapshot kernel.Snapshot, state runState, response model.Response,
	correction CompletionCorrection,
) (kernel.Snapshot, error) {
	if state.CompletionRepair || state.Budget.Usage.LLMCalls >= state.Budget.Limits.MaxLLMCalls {
		return runner.fail(ctx, snapshot, state, "agent.completion_repair_exhausted", ErrInvalidModelResponse)
	}
	state.CompletionRepair = true
	if content := strings.TrimSpace(response.Content); content != "" {
		state.Messages = append(state.Messages, model.Message{
			Role: model.RoleAssistant, Content: model.TextParts(content), ProviderReplay: model.CloneProviderReplay(response.ProviderReplay),
		})
	}
	state.Messages = withSystemGuidance(
		state.Messages,
		"Completion rejected by the Runtime: "+correction.Message+
			" The previous response was not delivered to the user. This is the only terminal repair attempt. Tools and delegation are unavailable. Finish using successful results already present in this transcript; clearly state gaps and never invent sources.",
	)
	state.BlockedToolKeys = normalizedToolKeys(append(state.BlockedToolKeys, correction.BlockedToolKeys...))
	state.RequireToolCall = false
	return runner.commitRunningStep(ctx, snapshot, state, snapshot.Checkpoint, nil, "agent.completion_corrected", correction.Code)
}

func compactCompletionPolicies(values []CompletionPolicy) []CompletionPolicy {
	result := make([]CompletionPolicy, 0, len(values))
	for _, value := range values {
		if value != nil {
			result = append(result, value)
		}
	}
	return result
}

func (runner *Runner) complete(
	ctx context.Context, snapshot kernel.Snapshot, state runState, response model.Response,
) (kernel.Snapshot, error) {
	result, err := terminalResult(response, state.OutputContract)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	state.Budget.Usage.OutputBytes = len(result.Content)
	if dimension := runtimebudget.Exceeded(state.Budget.Limits, state.Budget.Usage); dimension != "" {
		return runner.fail(
			ctx, snapshot, state, "agent."+string(dimension)+"_budget",
			fmt.Errorf("%w: %s", ErrBudgetExceeded, dimension),
		)
	}
	state.Messages = append(state.Messages, model.Message{
		Role: model.RoleAssistant, Content: model.TextParts(response.Content), ProviderReplay: model.CloneProviderReplay(response.ProviderReplay),
	})
	encodedState, err := encodeState(state)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	completed, err := runner.commitNativeTransition(ctx, snapshot, kernel.Mutation{
		Status: kernel.RunStatusCompleted, State: encodedState, Checkpoint: snapshot.Checkpoint,
		Result: result,
		Events: []kernel.EventDraft{{Type: "agent.completed", Message: "Agent loop completed"}},
	})
	if err == nil {
		runner.publishRunEvent(ctx, completed, EventRunCompleted, true)
	}
	return completed, err
}

func terminalResult(response model.Response, contract *model.OutputContract) (*kernel.Result, error) {
	if contract != nil {
		if err := validateStructuredDocument(contract, []byte(response.Content)); err != nil {
			return nil, err
		}
		if response.Refused || len(response.HostedToolCalls) > 0 || len(response.Artifacts) > 0 || len(response.Citations) > 0 {
			return nil, ErrOutputSchema
		}
		return &kernel.Result{ContentType: "application/json", Content: json.RawMessage(response.Content)}, nil
	}
	if len(response.HostedToolCalls) == 0 && len(response.Artifacts) == 0 && len(response.Citations) == 0 {
		encodedContent, err := json.Marshal(response.Content)
		if err != nil {
			return nil, errors.Join(ErrInvalidModelResponse, err)
		}
		return &kernel.Result{ContentType: "text", Content: encodedContent}, nil
	}
	value := Result{
		Content:         response.Content,
		HostedToolCalls: model.CloneHostedToolCalls(response.HostedToolCalls),
		Artifacts:       model.CloneArtifactRefs(response.Artifacts),
		Citations:       append([]string(nil), response.Citations...),
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, errors.Join(ErrInvalidModelResponse, err)
	}
	return &kernel.Result{ContentType: "agent_result", Content: encoded}, nil
}

func (runner *Runner) completeWithToolResult(
	ctx context.Context, snapshot kernel.Snapshot, state runState, result tools.ExecutionResult,
) (kernel.Snapshot, error) {
	if err := validateStructuredDocument(state.OutputContract, result.Content); err != nil {
		return runner.fail(ctx, snapshot, state, "agent.output_schema_invalid", err)
	}
	state.Budget.Usage.OutputBytes = len(result.Content)
	if dimension := runtimebudget.Exceeded(state.Budget.Limits, state.Budget.Usage); dimension != "" {
		return runner.fail(
			ctx, snapshot, state, "agent."+string(dimension)+"_budget",
			fmt.Errorf("%w: %s", ErrBudgetExceeded, dimension),
		)
	}
	encodedState, err := encodeState(state)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	completed, err := runner.commitNativeTransition(ctx, snapshot, kernel.Mutation{
		Status: kernel.RunStatusCompleted, State: encodedState,
		Result: &kernel.Result{
			ContentType: "application/json",
			Content:     append(json.RawMessage(nil), result.Content...),
		},
		Events: []kernel.EventDraft{
			{Type: EventToolCompleted, Message: result.Receipt.Disposition},
			{Type: "agent.completed", Message: "Terminal Tool completed the Agent loop"},
		},
	})
	if err == nil {
		runner.publishToolEvent(ctx, completed, EventToolCompleted, publicToolCompletionReceipt(state, result.Receipt))
		runner.publishRunEvent(ctx, completed, EventRunCompleted, true)
	}
	return completed, err
}

func (runner *Runner) fail(
	ctx context.Context, snapshot kernel.Snapshot, state runState, code string, cause error,
) (kernel.Snapshot, error) {
	// A business failure is not settlement of already dispatched siblings.
	// Never publish a terminal Run while the original batch is unresolved.
	if state.deferredToolCount() != 0 {
		return snapshot, errors.Join(ErrToolOutcomeUnknown, cause)
	}
	encoded, err := encodeState(state)
	if err != nil {
		return kernel.Snapshot{}, errors.Join(cause, err)
	}
	failed, transitionErr := runner.commitNativeTransition(ctx, snapshot, kernel.Mutation{
		Status: kernel.RunStatusFailed, State: encoded, Checkpoint: snapshot.Checkpoint,
		ErrorCode: code, ErrorDetail: cause.Error(),
		Events: []kernel.EventDraft{{Type: "agent.failed", Message: code}},
	})
	outcomeErr := errors.Join(cause, transitionErr)
	if transitionErr == nil {
		runner.publishRunEvent(ctx, failed, EventRunFailed, true)
	}
	return failed, outcomeErr
}
