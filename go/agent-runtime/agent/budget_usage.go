package agent

import (
	"errors"

	runtimebudget "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
)

func resolveRunLimits(defaults Limits, requested Limits) (Limits, error) {
	resolved, err := runtimebudget.TightenLimits(defaults, requested)
	if err != nil {
		return Limits{}, errors.Join(ErrInvalidRequest, err)
	}
	if resolved.MaxLLMCalls <= 0 || resolved.MaxToolCalls <= 0 || !validAgentLimits(resolved) {
		return Limits{}, ErrInvalidRequest
	}
	return resolved, nil
}

func sharedBudgetErrorCode(err error) string {
	if dimension, ok := runtimebudget.DeniedDimension(err); ok {
		return "agent.shared_" + string(dimension) + "_budget"
	}
	return "agent.shared_budget_exhausted"
}

func validAgentLimits(value Limits) bool {
	return runtimebudget.ValidLimits(value) && value.MaxStateBytes == 0 &&
		value.MaxChildRuns == 0 && value.MaxCostUnits == 0
}

func validAgentUsage(value runtimebudget.Usage) bool {
	return runtimebudget.ValidUsage(value) && value.StateBytes == 0 &&
		value.ChildRuns == 0 && value.CostUnits == 0
}

func chargeConsumedModelUsage(state *runState, receipt *model.Usage) (runtimebudget.Dimension, error) {
	if state == nil {
		return "", ErrInvalidRequest
	}
	var observed *runtimebudget.TokenUsage
	if receipt != nil {
		observed = &runtimebudget.TokenUsage{
			InputTokens: receipt.InputTokens, OutputTokens: receipt.OutputTokens,
			CacheReadTokens:  receipt.CacheReadTokens,
			CacheWriteTokens: receipt.CacheWriteTokens,
			ReasoningTokens:  receipt.ReasoningTokens,
		}
	}
	usage, err := runtimebudget.ChargeModelCall(state.Budget.Usage, observed)
	if err != nil {
		return "", errors.Join(ErrInvalidModelResponse, err)
	}
	state.Budget.Usage = usage
	if receipt == nil && runtimebudget.HasTokenLimits(state.Budget.Limits) {
		return "", ErrUsageUnavailable
	}
	return runtimebudget.Exceeded(state.Budget.Limits, usage), nil
}

func telemetryModelUsage(value *model.Usage) runtimebudget.Usage {
	if value == nil {
		return runtimebudget.Usage{}
	}
	total := value.InputTokens + value.OutputTokens
	if value.InputTokens < 0 || value.OutputTokens < 0 || total < 0 {
		total = 0
	}
	return runtimebudget.Usage{
		InputTokens: value.InputTokens, OutputTokens: value.OutputTokens, TotalTokens: total,
		CacheReadTokens: value.CacheReadTokens, CacheWriteTokens: value.CacheWriteTokens,
		ReasoningTokens: value.ReasoningTokens,
	}
}
